package wire

// The HTTP doorway to the socket: how a native client (the phone) turns a
// pairing code or the password into the credential it presents on every /ws
// dial, and how it hands that credential back.
//
// It lives here, beside the WebSocket vocabulary, for the reason the rest of
// this package exists: these shapes are a contract between catway and an
// out-of-tree client, and a copy kept on each side is a copy that drifts. The
// reply used to be a map literal in catway and a local struct in cats-mobile.
//
//	phone                                          catway
//	  │ POST /login                                  │
//	  │   password=<pairing code | password>         │
//	  │   device=<this phone's name>                 │  asks for a device grant
//	  │   Accept: application/json                   │
//	  │ ◀── LoginReply{Credential, GrantID} ──────── │  durable, revocable (N-082)
//	  │     or LoginReply{Session, ExpiresAt}        │  an older catway, or no grant table
//	  │                                              │
//	  │ GET /ws   Authorization: Bearer <Bearer()>   │
//	  │                                              │
//	  │ POST /device/v1/unpair  (Bearer)             │  "Forget this device"
//	  │ ◀── DeviceUnpairReply{GrantID} ───────────── │  the grant is gone server-side
//
// Everything is additive over the reply catway has always sent: a client that
// sends no device field gets {session, expires_at} exactly as before, and a
// client that sends one to a catway predating device grants gets the same
// (the field is ignored there), which Bearer() reads correctly either way.

// PathLogin is where a credential is exchanged. A browser posts the form and
// receives a cookie; a client sending Accept: application/json receives a
// LoginReply in the body instead.
const PathLogin = "/login"

// Form fields of a POST to PathLogin (application/x-www-form-urlencoded).
const (
	// LoginFieldPassword carries the credential being exchanged: the shared
	// password, or a single-use pairing code from `catctl pair`. The name is
	// the login form's, which is why a pairing code rides under "password".
	LoginFieldPassword = "password"

	// LoginFieldDevice asks for a durable device grant instead of a session,
	// and its value is the name this device goes by in `catctl device-grants`
	// (a phone model, say). Its presence is the request; an empty value still
	// asks, and leaves the grant unnamed unless the operator labelled the code.
	//
	// It is honoured only on the JSON path. A browser keeps its cookie session,
	// because a cookie is the only credential a browser's WebSocket upgrade can
	// carry, and a durable cookie would be a second, unrevocable-by-device kind
	// of credential for no client that needs one.
	LoginFieldDevice = "device"
)

// LoginReply is the JSON body of a successful (or refused) login.
//
// Exactly one of Session and Credential is set on success:
//
//   - Credential is a device grant ("catsdev_…"): it does not expire, it
//     survives catway restarts, and it ends only when revoked, from the desk
//     (`catctl revoke-device-grant <GrantID>`) or by the device itself
//     (PathDeviceUnpair). GrantID is its public handle.
//   - Session is an ordinary session: it lapses at ExpiresAt (Unix seconds)
//     and on any catway restart. A client gets one when it did not ask for a
//     grant, or when the catway could not mint one (an older catway, or one
//     whose grant table would not open).
//
// Error is set, alone, on a 401.
type LoginReply struct {
	Session    string `json:"session,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"`
	Credential string `json:"credential,omitempty"`
	GrantID    string `json:"grant_id,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Bearer is the value to present as "Authorization: Bearer …" from now on:
// the device grant when one was issued, else the session.
func (r LoginReply) Bearer() string {
	if r.Credential != "" {
		return r.Credential
	}
	return r.Session
}

// Durable reports whether the reply carries a device grant, i.e. whether the
// credential will outlive a catway restart.
func (r LoginReply) Durable() bool { return r.Credential != "" }

// PathDeviceUnpair revokes the device grant the request is authenticated with
// (POST, Authorization: Bearer <credential>). It is how a device that forgets
// a desk cleans up the desk's end too, so the grant does not linger in
// `catctl device-grants` as a credential nobody holds.
//
// A request authenticated with anything else (the password, a session) has
// no grant to revoke and is answered 400; a credential the desk no longer
// accepts gets the login guard's redirect; a catway predating device grants
// answers 404. A client treats any non-2xx as "nothing to clean up here", and
// forgets the desk regardless: the operator can still revoke a stray grant
// with `catctl revoke-device-grant`.
const PathDeviceUnpair = "/device/v1/unpair"

// DeviceUnpairReply is the JSON body of a successful unpair.
type DeviceUnpairReply struct {
	GrantID string `json:"grant_id"`
}
