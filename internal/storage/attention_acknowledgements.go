package storage

import (
	"context"
	"time"
)

// AttentionAcknowledgement is one stored acknowledgement: when a
// person acknowledged one attention item.
type AttentionAcknowledgement struct {
	ItemID         string
	AcknowledgedAt time.Time // stored as RFC 3339 with nanoseconds, UTC
	Attribution
}

// AttentionAcknowledgementStore records the acknowledged attention items.
type AttentionAcknowledgementStore interface {
	// SaveAttentionAcknowledgement commits the row and e together or neither,
	// and refuses an e without a time or an Actor. The row takes its
	// Attribution from e, not from ack, so both name one caller.
	SaveAttentionAcknowledgement(ctx context.Context, ack AttentionAcknowledgement, e AuditEvent) error
	DeleteAttentionAcknowledgements(ctx context.Context, itemIDs []string) error
	ListAttentionAcknowledgements(ctx context.Context) ([]AttentionAcknowledgement, error)
}
