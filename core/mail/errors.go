package mail

import "github.com/yongjohnlee80/golib/errs"

// The mail.* verbs' public codes, in the module's range (core/module codes.go),
// docs/decisions/crew.md#three-modules-and-one-protocol.
const (
	CodeNoRecipient int64 = -32110 // an address that resolves to no profile or live session
	CodeKeyReused   int64 = -32111 // an idempotency key already names another message
	CodeTooLarge    int64 = -32112 // a body past MaxBody
	CodeLeaseLost   int64 = -32113 // the caller no longer holds the delivery's lease
	CodeAmbiguous   int64 = -32114 // a bare name that two or more scopes' profiles have, none the sender's
	CodeDone        int64 = -32115 // a show of the caller's own delivery, already acked (or replied to)
	CodeEnded       int64 = -32116 // a show of the caller's own delivery, whose message expired or fell back
)

var (
	// ErrNoRecipient is an address that resolves to nothing: no active profile, or no live session.
	ErrNoRecipient = errs.Sentinel(errs.ErrInvalidArgument, "mail: no such recipient")

	// ErrAmbiguous is a bare name the sender's scope has no profile of, that two or more other
	// scopes do: the message names each one as name@scope, the address that reaches it.
	ErrAmbiguous = errs.Sentinel(errs.ErrInvalidArgument, "mail: the name is ambiguous")

	// ErrUnreachable is a send to fire (Send.Fire) whose recipient's doorbell didn't ring: nothing
	// was stored, or its delivery was withdrawn (or handed over: ErrHandedOver).
	ErrUnreachable = errs.Sentinel(errs.ErrPrecondition, "mail: the recipient's doorbell didn't ring")

	// ErrHandedOver is a send to fire whose doorbell didn't ring, and whose message reaches its recipient all
	// the same, or the user (docs/decisions/crew.md#the-fallback-exactly-once): it waits in the mailbox of an
	// agent that reads its own mail, or has fallen back. The caller must not send it any other way. It is an
	// ErrUnreachable too.
	ErrHandedOver = errs.Sentinel(ErrUnreachable, "it waits for the recipient, or the user has it")

	// ErrKeyReused is a send or reply whose key a different message already holds.
	ErrKeyReused = errs.Sentinel(errs.ErrPrecondition, "mail: the key names another message")

	// ErrTooLarge is a body past MaxBody.
	ErrTooLarge = errs.Sentinel(errs.ErrInvalidArgument, "mail: the body is too large")

	// ErrLeaseLost is an ack, renew or reply under a lease the caller no longer holds.
	ErrLeaseLost = errs.Sentinel(errs.ErrPrecondition, "mail: the lease is lost")

	// ErrDone is mail.show of the caller's own delivery that is acked: it is handled, so there is
	// nothing to show or answer again. Its own code, not lease_lost's, so an agent that shows a
	// delivery after its ack can tell the ack landed (a lapsed lease is still lease_lost).
	ErrDone = errs.Sentinel(errs.ErrPrecondition, "mail: the delivery is done")

	// ErrEnded is mail.show of the caller's own delivery that will never be its to answer: it failed,
	// it expired or its message passed its expiry, it was withdrawn (handed to its host as a fallback),
	// or it was merged into another delivery.
	ErrEnded = errs.Sentinel(errs.ErrPrecondition, "mail: the delivery has ended")

	// ErrInvalid is a param the mail verbs refuse; the message names it. It answers as invalid
	// params.
	ErrInvalid = errs.Sentinel(errs.ErrInvalidArgument, "mail: invalid")

	// errRecipientGone is a disposition, never a verb's failure
	// (docs/decisions/crew.md#durable-mail): the delivery is inserted failed, why=recipient_gone,
	// and the operation that made it still commits.
	errRecipientGone = errs.Sentinel(errs.ErrPrecondition, "mail: the recipient is gone")
)
