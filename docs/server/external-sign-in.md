# External sign-in: OIDC single sign-on and proxy assertions

People can sign in to Sortie with an identity that somebody else vouches for: an identity provider over OIDC (single sign-on), or a reverse proxy that has already authenticated them (a proxy assertion). Sortie still owns the user, the roles, and the audit trail. The external party only says who the person is and in which groups. Both ways are authenticators in the one [chain](authentication.md#the-order-of-authenticators) that decides every request, beside local passwords and API tokens.

Why Sortie keeps accounts of its own instead of leaving identity to a proxy is decided in [ADR-0047](../decisions/0047-own-operator-accounts-in-the-store-and-authenticate-them-on-one-listener.md).

## Linking an external identity to a user

An external identity is the pair of issuer and subject: who vouches, and the name that the issuer uses for the person. OIDC and proxy assertions link into the same table, [`external_identities`](../storage/tables-identity.md#external_identities).

- **The link MUST be by issuer and subject, never by email address.**
- **First sign-in.** Sortie creates the user when an identity signs in for the first time through OIDC. The [audit event](audit-trail.md#what-leaves-an-event) names the new user as the actor.
- **Disabled users.** The identity of a disabled user still leads to that user, so the person is refused and not created again.

## OIDC sign-in

OIDC sign-in uses the authorization code flow with PKCE, which Sortie runs at the server. It ends in the same kind of [browser session](sessions-and-passwords.md#browser-sessions) as a sign-in with a password.

The cookie that spans the redirect to the identity provider is `SameSite=Lax`, because the browser comes back from another site and would not send a `Strict` cookie then. The session cookie itself stays [`Strict`](sessions-and-passwords.md#the-session-cookie).

SAML is reached only through an OIDC broker. Sortie does not speak SAML itself.

### Group to role mapping

Groups of the identity provider map to [role bindings](authentication.md#role-bindings-and-scopes) whose subject is a group. Sortie reads the groups at the sign-in and again when the session is refreshed.

A strict switch refuses a sign-in that maps to no role.

A role that the provider takes away ends, also when it was the last administrator's. Sortie MUST NOT answer with the [refusal that protects the last administrator](authentication.md#administrators), because it would turn into a failed sign-in of that person. A role given in Sortie is not touched.

### Break-glass administrators

Local administrators remain beside single sign-on, as the way in when the identity provider fails. An administrator from the provider has no password in Sortie, so it does not replace [the last one who has](authentication.md#administrators). Once single sign-on works, local sign-in is for administrators only (`admins_only`). Whoever controls the host can also [recover access](admin-commands.md#recovery) without the provider.

## Proxy assertion

A proxy-assertion authenticator accepts the identity that a proxy in front of Sortie states for a request. It does not need OIDC in Sortie, and MAY be used without it.

- **Signed JWT.** Sortie verifies the signature against the keys of the proxy, and checks the audience and the issuer. This comes before plain headers.
- **Plain identity headers** are accepted only from peers in a list of their own. The list is empty by default and MUST be separate from [`server.trusted_proxies`](http-server.md#what-a-proxy-reports). A peer that may report `https` is not thereby trusted to name a person.

## Personal tokens of a removed user

A [personal API token](api-tokens.md#personal-tokens) does not ask the identity provider, so it would outlive the removal of its user there. Without SCIM, which would report the removal, the personal tokens of a single sign-on user who was removed at the provider stop after a period without a sign-in.
