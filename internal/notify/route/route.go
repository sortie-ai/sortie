// Package route selects the destinations of an outbound event and
// delivers it to them. A [Router] turns the notifications configuration
// and the deprecated tracker comment settings into one subscription
// table, owns the notifier destinations the main process builds, and
// wraps the tracker adapter as the built-in tracker_comment destination,
// which posts the public rendering of an event and records the identity
// of the comment it created.
//
// The package registers no notifier kind and imports no notifier kind
// package: the caller supplies a [NotifierRegistry], so the orchestrator
// can publish events without resolving a kind itself. Start with
// [NewRouter], then call [Router.Update] on every configuration
// snapshot, [Router.Route] at a producer's decision point, and
// [Delivery.Deliver] where the write runs.
package route

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/registry"
)

// PostedCommentRecorder stores the identity of a comment posted on an issue.
type PostedCommentRecorder interface {
	AddPostedComment(ctx context.Context, issueID, commentID string) error
}

// NotifierRegistry resolves a notifications kind to its constructor and
// metadata.
type NotifierRegistry interface {
	Get(kind string) (registry.NotifierConstructor, error)
	Meta(kind string) (registry.NotifierMeta, bool)
}

// Inputs is everything the subscription table derives from.
type Inputs struct {
	Entries  []config.NotificationBackend
	Comments config.TrackerCommentsConfig

	// CommentEscalations lists the escalation types whose producer runs
	// escalation: comment.
	CommentEscalations []domain.EventType

	// LoadGeneration changes each time a load promotes different workflow
	// content.
	LoadGeneration uint64
}

// target is one destination a delivery sends to.
type target struct {
	destination string
	kind        string
	notifier    domain.Notifier
	templates   *render.Templates
}

type eventSet map[domain.EventType]struct{}

func newEventSet(types ...domain.EventType) eventSet {
	set := make(eventSet, len(types))
	for _, t := range types {
		set[t] = struct{}{}
	}
	return set
}

func (s eventSet) has(t domain.EventType) bool {
	_, ok := s[t]
	return ok
}

// snapshot is one immutable routing state.
type snapshot struct {
	entries          []config.NotificationBackend
	generation       uint64
	destinations     []domain.Notifier   // aligned with entries; nil where an entry is no main-process destination
	templates        []*render.Templates // aligned with entries; nil where an entry has none
	entryEvents      []eventSet          // aligned with entries; nil for a tracker_comment entry
	trackerEvents    eventSet
	trackerTemplates *render.Templates
	hasTrackerEntry  bool
}

// Router routes orchestrator events to the destinations the
// configuration subscribes to them. Route is safe for concurrent use;
// Update must be called from a single goroutine.
type Router struct {
	tracker   domain.TrackerAdapter
	posted    PostedCommentRecorder
	posting   *postingRegister
	notifiers NotifierRegistry
	logger    *slog.Logger
	source    string
	state     atomic.Pointer[snapshot]
}

// postingRegister counts the tracker-comment sends in flight per issue so a
// reader of the posted-comment record can wait for the rows those sends are
// about to write. It is safe for concurrent use.
type postingRegister struct {
	mu       sync.Mutex
	inFlight map[string]int // guarded by mu
	// released is closed and replaced whenever any count reaches zero;
	// waiters recheck their own issue after it closes. Guarded by mu.
	released chan struct{}
}

func newPostingRegister() *postingRegister {
	return &postingRegister{inFlight: make(map[string]int), released: make(chan struct{})}
}

func (p *postingRegister) begin(issueID string) {
	p.mu.Lock()
	p.inFlight[issueID]++
	p.mu.Unlock()
}

func (p *postingRegister) end(issueID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight[issueID]--; p.inFlight[issueID] > 0 {
		return
	}
	delete(p.inFlight, issueID)
	close(p.released)
	p.released = make(chan struct{})
}

// await returns nil once no send for issueID is in flight, or ctx.Err() when
// ctx ends first.
func (p *postingRegister) await(ctx context.Context, issueID string) error {
	for {
		p.mu.Lock()
		if p.inFlight[issueID] == 0 {
			p.mu.Unlock()
			return nil
		}
		released := p.released
		p.mu.Unlock()

		select {
		case <-released:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// AwaitTrackerComments returns nil once no tracker_comment send for issueID
// is in flight, at once when none is, and the context's error when ctx ends
// first. A nil Router returns nil.
func (r *Router) AwaitTrackerComments(ctx context.Context, issueID string) error {
	if r == nil {
		return nil
	}
	return r.posting.await(ctx, issueID)
}

// NewRouter returns a Router with empty inputs installed. A nil tracker
// means no tracker_comment destination exists. The tracker_comment
// destination records the identity of each comment it posts through posted;
// a nil posted records nothing. A nil logger falls back to
// [slog.Default]; Delivery.Deliver logs a template that fell back to
// built-in text through it. A nil notifiers builds no notifier
// destination. The host name is read once and stamps every event that
// carries no source.
func NewRouter(tracker domain.TrackerAdapter, posted PostedCommentRecorder, notifiers NotifierRegistry, logger *slog.Logger) *Router {
	if logger == nil {
		logger = slog.Default()
	}
	r := &Router{tracker: tracker, posted: posted, posting: newPostingRegister(), notifiers: notifiers, logger: logger}
	if host, err := os.Hostname(); err == nil {
		r.source = host
	}
	r.state.Store(buildSnapshot(Inputs{}, r.tracker != nil, nil, nil))
	return r
}

// Update installs the subscription table built from in. The
// main-process destinations are constructed and the entries' templates
// compiled only when in.Entries differs from the installed entries. When
// they are equal but in.LoadGeneration differs from the installed one, the
// installed templates stay and each logs its fallback warning once more. A
// lookup, constructor, or template failure returns the error
// [CheckDestinations] reports and leaves the installed state, generation
// included, untouched.
func (r *Router) Update(in Inputs) error {
	current := r.state.Load()

	destinations, templates := current.destinations, current.templates
	switch {
	case !reflect.DeepEqual(in.Entries, current.entries):
		built, compiled, err := buildDestinations(in.Entries, r.notifiers)
		if err != nil {
			return err
		}
		destinations, templates = built, compiled
	case in.LoadGeneration != current.generation:
		for _, set := range templates {
			if set != nil {
				set.Rearm()
			}
		}
	}

	r.state.Store(buildSnapshot(in, r.tracker != nil, destinations, templates))
	return nil
}

func buildSnapshot(in Inputs, hasTracker bool, destinations []domain.Notifier, templates []*render.Templates) *snapshot {
	snap := &snapshot{
		entries:       in.Entries,
		generation:    in.LoadGeneration,
		destinations:  destinations,
		templates:     templates,
		entryEvents:   make([]eventSet, len(in.Entries)),
		trackerEvents: newEventSet(),
	}

	var explicit *config.NotificationBackend
	for i := range in.Entries {
		entry := &in.Entries[i]
		if entry.Kind == domain.TrackerCommentKind {
			explicit = entry
			snap.trackerTemplates = templates[i]
			continue
		}
		snap.entryEvents[i] = newEventSet(entry.Events...)
	}

	snap.hasTrackerEntry = explicit != nil

	if !hasTracker {
		return snap
	}

	tracker := snap.trackerEvents
	if explicit != nil {
		for _, t := range explicit.Events {
			tracker[t] = struct{}{}
		}
	}
	if in.Comments.OnDispatch {
		tracker[domain.EventTypeSessionStarted] = struct{}{}
	}
	if in.Comments.OnCompletion {
		tracker[domain.EventSessionCompleted] = struct{}{}
		tracker[domain.EventSessionStopped] = struct{}{}
	}
	if in.Comments.OnFailure {
		tracker[domain.EventSessionFailed] = struct{}{}
	}
	for _, t := range in.CommentEscalations {
		tracker[t] = struct{}{}
	}
	if explicit == nil {
		tracker[domain.EventAutoMergeMerged] = struct{}{}
		tracker[domain.EventBudgetHeld] = struct{}{}
	}
	return snap
}

// commentsOn reports whether n is a tracker comment. The end of a handoff
// hold is one by default although an ordinary CI escalation, the same event,
// is not.
func (s *snapshot) commentsOn(n domain.Notification) bool {
	if s.trackerEvents.has(n.Envelope.EventType) {
		return true
	}
	_, handoffEnd := n.Message.Facts.(domain.HandoffEscalationFacts)
	return handoffEnd && !s.hasTrackerEntry
}

// Route selects the destinations of n against the installed state and
// stamps the envelope fields the producer left empty. A nil Router and
// an event type that [domain.EventType.FromOrchestrator] rejects yield
// an empty [Delivery].
func (r *Router) Route(n domain.Notification) Delivery {
	if r == nil || !n.Envelope.EventType.FromOrchestrator() {
		return Delivery{}
	}

	snap := r.state.Load()
	eventType := n.Envelope.EventType

	var targets []target
	if r.tracker != nil && snap.commentsOn(n) {
		targets = append(targets, target{
			destination: domain.TrackerCommentKind,
			kind:        domain.TrackerCommentKind,
			notifier:    trackerComment{adapter: r.tracker, posted: r.posted, register: r.posting, logger: r.logger},
			templates:   snap.trackerTemplates,
		})
	}
	for i, destination := range snap.destinations {
		if destination == nil || !snap.entryEvents[i].has(eventType) {
			continue
		}
		targets = append(targets, target{
			destination: fmt.Sprintf("notifications[%d]", i),
			kind:        snap.entries[i].Kind,
			notifier:    destination,
			templates:   snap.templates[i],
		})
	}
	if len(targets) == 0 {
		return Delivery{}
	}

	r.stamp(&n.Envelope)
	return Delivery{notification: n, targets: targets, logger: r.logger}
}

func (r *Router) stamp(envelope *domain.NotificationEnvelope) {
	if envelope.NotificationID == "" {
		envelope.NotificationID = rand.Text()
	}
	if envelope.Timestamp == "" {
		envelope.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if envelope.Source == "" {
		envelope.Source = r.source
	}
}

// Delivery is the set of destinations one routed event reaches. The
// zero value is empty.
type Delivery struct {
	notification domain.Notification
	targets      []target
	logger       *slog.Logger
}

// Empty reports whether the event has no destination.
func (d Delivery) Empty() bool {
	return len(d.targets) == 0
}

// EventType returns the type of the routed event, empty for an empty
// delivery built by the zero value.
func (d Delivery) EventType() domain.EventType {
	return d.notification.Envelope.EventType
}

// Deliver sends the event to every destination concurrently with ctx,
// waits for all sends, and returns one outcome per destination:
// tracker_comment first, then the notifications entries by index. A
// destination whose templates cover the event sends the template's text;
// every other destination sends the built-in text. An empty delivery
// returns nil without sending.
func (d Delivery) Deliver(ctx context.Context) Outcomes {
	if d.Empty() {
		return nil
	}

	outcomes := make(Outcomes, len(d.targets))
	var wg sync.WaitGroup
	for i, t := range d.targets {
		wg.Go(func() {
			outcomes[i] = Outcome{
				Destination: t.destination,
				Kind:        t.kind,
				Err:         sendTo(ctx, t.notifier, t.templates, d.notification, d.logger),
			}
		})
	}
	wg.Wait()
	return outcomes
}

// SplitTrackerComment divides d into the delivery holding its
// tracker_comment target, if it has one, and the delivery holding every
// other target in order. Both carry the same stamped notification, and
// either can be empty.
func (d Delivery) SplitTrackerComment() (tracker, others Delivery) {
	tracker.notification, tracker.logger = d.notification, d.logger
	others.notification, others.logger = d.notification, d.logger
	for _, t := range d.targets {
		if t.kind == domain.TrackerCommentKind {
			tracker.targets = append(tracker.targets, t)
			continue
		}
		others.targets = append(others.targets, t)
	}
	return tracker, others
}

// Outcome is the result of one destination's send.
type Outcome struct {
	// Destination is "tracker_comment" or "notifications[<i>]".
	Destination string

	// Kind is the destination's notifications kind.
	Kind string

	// Err is the send error, nil on success.
	Err error
}

// Outcomes lists the outcomes of one delivery in target order.
type Outcomes []Outcome

// TrackerComment reports whether tracker_comment was a target and, when
// it was, its send error.
func (o Outcomes) TrackerComment() (received bool, err error) {
	for _, outcome := range o {
		if outcome.Kind == domain.TrackerCommentKind {
			return true, outcome.Err
		}
	}
	return false, nil
}
