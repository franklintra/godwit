package webui

// Account is a sender the page can pick.
type Account struct {
	// ID and Email identify the account.
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

// SignatureChoice is a signature the page can put in the draft.
type SignatureChoice struct {
	// ID and Name identify the signature; Name is the user's.
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Attachment is a file attached to the draft.
type Attachment struct {
	// ID names it to RemoveAttachment; Size is in bytes.
	ID       int64  `json:"id"`
	Filename string `json:"filename"`
	Size     int    `json:"size"`
}

// ComposeState is what a compose page shows when it opens.
type ComposeState struct {
	// DraftID is the window's draft; Accounts are the senders to pick from.
	DraftID  int64     `json:"draftId"`
	Accounts []Account `json:"accounts"`
	// Signatures are the signatures to pick from, oldest first.
	Signatures []SignatureChoice `json:"signatures"`
	// From is the sending account's ID.
	From int64 `json:"from"`
	// To, Cc, Bcc, ReplyTo and Subject are the header fields as stored.
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	ReplyTo string   `json:"replyTo"`
	Subject string   `json:"subject"`
	// Body is the editable part as sanitized HTML.
	Body string `json:"body"`
	// Quote is read-only plain text. SignatureHTML is the signature as
	// sanitized HTML, its images as data: URLs (core.SignatureShown), ""
	// for none: the page shows it as is, read-only.
	Quote         string `json:"quote"`
	SignatureHTML string `json:"signatureHtml"`
	// Attachments are the draft's files, its images in the body not among
	// them; Images are those images as data: URLs by Content-ID, for showing
	// the Body's cid: sources (core.Service.DraftImageFiles).
	Attachments []Attachment      `json:"attachments"`
	Images      map[string]string `json:"images"`
	// Revision is what the next save must pass; Theme styles the page.
	Revision int64 `json:"revision"`
	Theme    Theme `json:"theme"`
	// UpdatedAt is when the draft was last stored, in Unix milliseconds.
	UpdatedAt int64 `json:"updatedAt"`
	// ScheduledFor is the draft's original send time in Unix milliseconds, or 0 if none.
	ScheduledFor int64 `json:"scheduledFor"`
	// Locale selects the shared catalog bundled with the page.
	Locale string `json:"locale"`
	// Wit is what the Wit panel offers, as WitInfo.
	Wit WitInfo `json:"wit"`
	// FromProgram is core.Draft.FromProgram: a program wrote or changed the
	// draft, so the page asks the user to check it before sending (ADR 0043).
	FromProgram bool `json:"fromProgram"`
	// OpenPGP is how the draft is signed and encrypted when sent.
	OpenPGP OpenPGP `json:"openpgp"`
}

// OpenPGP is a draft's OpenPGP choices as the page shows them (ADR 0046).
type OpenPGP struct {
	// Available: the sending account has an OpenPGP key, so the page offers
	// the choices; without one they are off.
	Available bool `json:"available"`
	// Sign and Encrypt are core.DraftOpenPGP's: Encrypt is off, auto or on.
	Sign    bool   `json:"sign"`
	Encrypt string `json:"encrypt"`
}

// ComposeEdit is what the page saves: the fields it edits, and the revision
// they were made against.
type ComposeEdit struct {
	// To, Cc, Bcc, ReplyTo, Subject and Body (HTML) are the edited fields, as
	// in ComposeState; Revision is the one they were made against.
	To       []string `json:"to"`
	Cc       []string `json:"cc"`
	Bcc      []string `json:"bcc"`
	ReplyTo  string   `json:"replyTo"`
	Subject  string   `json:"subject"`
	Body     string   `json:"body"`
	Revision int64    `json:"revision"`
}

// SaveResult is the outcome of a save.
type SaveResult struct {
	// Revision is the draft's new revision, to pass to the next save.
	Revision int64 `json:"revision"`
	// Conflict means the draft changed elsewhere: nothing was saved.
	Conflict bool `json:"conflict"`
}

// Change is the outcome of an account switch or an attachment change.
type Change struct {
	// Revision and Attachments are the draft's after the change.
	Revision    int64        `json:"revision"`
	Attachments []Attachment `json:"attachments"`
	// Conflict means the draft changed elsewhere: nothing was done.
	Conflict bool `json:"conflict"`
	// SignatureHTML is the draft's signature as ComposeState has it.
	SignatureHTML string `json:"signatureHtml"`
	// UpdatedAt is when the draft was last stored, in Unix milliseconds.
	UpdatedAt int64 `json:"updatedAt"`
	// OpenPGP is the draft's after the change: another account may have
	// another key, or none.
	OpenPGP OpenPGP `json:"openpgp"`
}

// AttachResult is the outcome of adding files: a partial success is no error.
type AttachResult struct {
	Change
	// TooLarge are the files over the size limit; Failed those that failed
	// for another reason (logged).
	TooLarge []string `json:"tooLarge"`
	Failed   []string `json:"failed"`
	// Images are the images added for the body, in order; NotImage the files
	// refused for it, not being a png, jpeg, gif or webp.
	Images   []InlineImage `json:"images"`
	NotImage []string      `json:"notImage"`
}

// InlineImage is an image the draft's body may show.
type InlineImage struct {
	// CID is its Content-ID: the body shows it as <img src="cid:CID">. URL
	// is it as a data: URL, for showing only (never saved).
	CID string `json:"cid"`
	URL string `json:"url"`
}

// SendWarning is a plugin's word about the draft.
type SendWarning struct {
	// Plugin is its name; Message what it said.
	Plugin  string `json:"plugin"`
	Message string `json:"message"`
}

// SendResult is the outcome of a send.
type SendResult struct {
	// Sent means it is in the outbox and the window closes.
	Sent bool `json:"sent"`
	// Conflict means the draft is not at the revision sent: nothing was sent.
	Conflict bool `json:"conflict"`
	// Warnings, with Digest, need the user's go-ahead: Send again with Digest.
	Warnings []SendWarning `json:"warnings"`
	Digest   string        `json:"digest"`
	// Blocked is the plugin that refused the draft, and its message.
	Blocked *SendWarning `json:"blocked"`
}
