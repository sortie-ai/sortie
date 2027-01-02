# Dashboard access: sign-in screens, session duties, and serving of `/ui/`

This page describes how the dashboard is loaded, which screen a caller gets, and what its requests mean for a browser session. The server decides who gets in and when a session ends, and the rules for that are in [authentication.md](authentication.md) and [sessions-and-passwords.md](sessions-and-passwords.md). The dashboard has duties of its own, because only the browser knows whether a person acted. What the screens show after that is described in [dashboard.md](dashboard.md).

## Which screen a caller sees

The state answer decides, by status, code, and member, never by message text:

| Answer to `GET /api/v1/state` | Screen |
| --- | --- |
| Served | The dashboard |
| `401` `authentication_required` with `setup` | First setup |
| `401` `authentication_required` without `setup` | Sign-in. It says that the session ended, if this tab was signed in |
| `403` `host_not_allowed` | "This address is not allowed yet", with the configuration lines |
| Any other `403` with a code | Sign-in, with the reason |
| `503`, another status, or no answer | At the first read, the dashboard frame, which says that Sortie is not answering. Later, no change |

- No screen is drawn before the first answer.
- A `401` `authentication_required` of any other request moves the tab too. A `403` of another request refuses only that request.
- After a session has ended or a person signed out, the sign-in screen stays until somebody signs in or the page is loaded again. That is so also on a server that serves the same browser without a credential, so that a signed-out person is not let back in by the network.
- The other tabs of the browser follow when a session ends. Where the tabs share a stream, they also follow when somebody signs in again.
- Leaving the dashboard drops the fetched data. When the state is served for another user, the page is loaded again.

**A closed stream has no status.** When the stream fails or stays silent for 45 seconds, a tab that shows the dashboard MUST request the state, also when it is hidden or paused. It sends one such request at a time and does not retry it. A `401` ends the session in the tab. A `503` or no answer says only that the server could not check, so the page stays and the stream goes on reopening.

## Requests that no person caused

Only actions of a person [extend a session](sessions-and-passwords.md#what-extends-a-session). The dashboard MUST therefore send `Sortie-Automatic: 1` with each request to the JSON API that no action caused, except the change stream, which cannot carry a header and [never extends a session](sessions-and-passwords.md#what-extends-a-session). Examples are a fetch after a change signal or at `quiet_at`, when a tab becomes visible or the network returns, a retry, and a request whose bounds move at midnight.

One function sends all other requests and sets the header, so that no caller can forget it. It marks a request unless a person acted in this tab within the last 5 seconds.

- **Actions** are a trusted `pointerdown`, `keydown`, or `click`, a `popstate`, because the back button is outside the page, and the load of the page.
- **Not actions** are a tab that becomes visible, a focused window, a returned network, a timer, a message of the stream, and an event made by a script. A covering window that moves away also makes a tab visible.
- **The age comes from the wall clock**, because a monotonic clock can stand still while the computer sleeps. A negative age counts as old.

An automatic request within those 5 seconds goes unmarked, which moves the end of the session by at most that long.

## Credentials and links

- The dashboard authenticates by the session cookie alone, which its requests and its stream carry. It never sends an API token.
- **Over plain HTTP from another machine**, the dashboard tests the transport before it sends a password or a link token, with an exchange that holds an empty token ([http-server.md](http-server.md)).
- **Link pages.** `/ui/setup`, `/ui/invite`, and `/ui/reset` take the token from the URL fragment, which no request line or log carries. The page checks the token by an exchange with an empty password, which spends nothing.
- **The token leaves the address** once Sortie has answered for it, with a `400` or with `401` `link_not_valid`. The history entry is replaced. After any other answer it stays, so that a reload can try again.
- **A token stays in memory.** This holds for the token of a link page, and for a token or link that a dialog has just created, which the dialog drops when it closes. Such a value MUST NOT enter browser storage, history state, a cache, or the console.

## Exposure banner

While the state answer has `exposure` and `sign_in_remedy`, the dashboard MUST show a banner on every screen of an admitted caller, until a person dismisses it. It warns that anyone who reaches the address can use Sortie. When a deployment counts as exposed, and why the finding is in the state answer, is described in [authentication.md](authentication.md).

- It says how to turn sign-in on, by `sign_in_remedy`. When it knows `Host` values that were served and are not listed, it also gives the `server.allowed_hosts` lines for them and says to leave out unknown names.
- A dismissal changes nothing on the server. The browser keeps the names that were dismissed, and the banner returns with the first name that is not among them. A banner without names stays away once any banner was dismissed. Where the browser refuses storage, a dismissal lasts until the page is loaded again.

## How `/ui/` is served

The application is compiled into the binary, and Sortie never reads it from the file system. `GET /` answers `302` with `Location: /ui/`, and `GET /ui` redirects there too.

| Path | Answer | `Cache-Control` |
| --- | --- | --- |
| `/ui/assets/{name}` for an existing `.js` or `.css` file | `200`, the file | `public, max-age=31536000, immutable` |
| `/ui/assets/{name}` for anything else, a directory included | `404`, plain text | none |
| Any other path under `/ui/` | `200`, the application document, or `304` when `If-None-Match` matches | `no-cache` |

- **Deep links.** The document answers every path that is not an asset, and the application resolves the path. A wrong address therefore answers `200`. No path outside `/ui/` answers the document.
- **Methods.** The route takes `GET` and `HEAD`. Another method answers `405` with `Allow: GET, HEAD` to an admitted caller, `401` to one that is not admitted, and `403` when it is cross-origin.
- **Anonymous.** The document and its assets need no credential in any mode, see [anonymous paths](authentication.md#anonymous-paths).
- **Validators.** The `ETag` is the SHA-256 digest of the document, computed once at startup. Assets have none, because their names change with their content. No answer has `Last-Modified`.
- **Content types.** The document is `text/html; charset=utf-8`. The types of `.js` and `.css` files come from a fixed table, because the registry of the host can hold a wrong type, and a browser then refuses the file. A build that emits another type needs a new row, else the file answers `404`.

The document and the assets carry `X-Content-Type-Options: nosniff` and this `Content-Security-Policy`:

```text
default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'
```

The document MUST load only files under `/ui/assets/` and carry no inline script, `style` element, or `style` attribute, because the policy blocks them. A library that injects `style` elements cannot be used for the same reason, and the dashboard cannot be framed by another page.
