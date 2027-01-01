package rpc

import "encoding/json"

// Roles a connection declares in hello.
const (
	RoleUI   = "ui"   // every exposed method plus UI-only methods (rpcbind/testdata/ui_methods.txt), for Godwit's own interface
	RoleFull = "full" // every method exposed to external programs (rpcbind/testdata/full_methods.txt), for the user's own programs
	RoleMCP  = "mcp"  // read, draft, request a send and delete through a hold, for godwit mcp
)

// mcpMethods is the mcp role's allowlist: reads that touch only stored data
// (including SearchContacts over local mail and cached address-book contacts,
// with no binary avatars or network requests, and the views: their stored
// definitions, conversations and why each is there, marking nothing read),
// drafts (their own header fields included, which core holds to
// mail.CheckHeaders: none that sets addresses, threading, the date or the
// content, nor one that redirects replies, receipts or bounces, so a draft
// still goes only where its recipients say; a read receipt request goes back
// to the draft's From address only; SetDraftFrom picks the account and
// 发件身份 a draft is sent as, as NewDraft picks the account; ListIdentities
// reads the stored ones), and RequestMCPSend, whose outcome core decides by
// the user's 通过 MCP 发送 setting. Nothing else
// sends, and besides AgentMailDeleteDraft, DeleteMail and UndoCleanup below
// nothing here deletes or moves mail, changes accounts, address books,
// settings, extensions or model services, or decides approvals.
// AttachmentText and SaveAttachmentCopy read one attachment of a message in
// the scope, downloading it from the user's own mail server if it is not on
// this device; that is their only network traffic, and what it brings goes into
// the attachment cache like the user's own downloads. The first returns its
// text, read by a process of its own; the second writes a copy into Godwit's
// own folder, under a name and path core picks, never one the program names,
// refuses the known kinds of programs, scripts and installers, and writes an
// audit row. Making a copy may delete the oldest ones, never anything else.
// AddAttachmentAt reads the file at a path the program names into a draft:
// with inline, as an image for its body, and only a png, jpeg, gif or webp
// (sniffed, stored without its metadata); without inline, any regular file
// the user can read, as it is, as an attachment (ADR 0064). Nothing is
// fetched from a URL or, on Windows, opened from a network path
// (core.ErrNetworkPath), and the file leaves the machine only if the draft is
// sent, which RequestMCPSend decides as for any draft.
// SetThreadDeadline sets or clears one conversation's 期限 on this device
// only, as the program source: it sends nothing, changes no mail, and cannot
// replace or clear one the user set (core checks the message it cites).
// SetDraftOpenPGP turns a draft's OpenPGP signing or encryption on or up,
// never off or down (core refuses a program's downgrade); it sends nothing.
// FindMessagesByMessageID is a read of stored data. OpenDraft and OpenMessage
// put a draft or a message the user already has on the user's screen in
// Godwit (starting its window if none is open) for the user to review: they
// return nothing of it and send nothing. OpenMessage marks the message read
// and loads remote images only as the user's settings allow; automatic AI
// summaries and quick replies do not run on initial open.
// Each returns only data inside the access scope the user gave the mcp role
// (ADR 0045, core/scope.go), what is outside it answering as missing; they
// behave as described otherwise.
// ListSimpleLoginAliases reads the cached SimpleLogin aliases, asking
// SimpleLogin nothing; SetDraftSimpleLoginAlias picks the alias a draft is
// sent from, a draft write like SetDraftFrom: it sends nothing and asks
// SimpleLogin nothing (the send that follows makes the reverse aliases,
// under RequestMCPSend's rules).
// The agent mail methods (ADR 0063) are mail-send-mcp's tools on the same
// rules: AgentMailAccounts reads the accounts and identities;
// AgentMailSend, AgentMailReply and AgentMailForward write a draft as the
// draft methods do and send it only through RequestMCPSend. Unlike
// AddAttachmentAt they attach any file at a path the program names, as
// mail-send-mcp did, and the files of the archived mail they forward. A
// reply or forward of archived mail reads the user's msgvault archive (a
// local database or, audited, over ssh to the host the user set; nothing
// when unset), refused while the scope limits the accounts. With a Hermes
// session they append a line to the follow-up ledger on this computer.
// AgentMailEditDraft changes a draft as SaveDraft, SetDraftFrom and the
// attachment methods do; AgentMailDeleteDraft deletes only a draft a
// program made (Draft.FromProgram), never one the user wrote, audited.
// StorageUsage reads what takes an account's space from stored mail (ADR
// 0071) and asks the account's own server for its quota, which only changes
// nothing; for an account given in part it counts the scope's mail and gives
// no quota.
// DeleteMail deletes mail for good (ADR 0071), the worst it does: the mail
// leaves the lists at once, moves to Trash on the account's own server and is
// deleted permanently when its hold (待删除期, 3 to 30 days, the user's
// setting) ends; until then UndoCleanup takes it back. Core skips protected
// mail (starred, answered, replied to, with a 期限, drafts, from someone the
// user wrote to, from the last 30 days) even when named, caps the mcp source
// at 5 GB or 20,000 messages a day (past it the delete becomes a cleanup list
// for the user), and audits each batch; the user's AI 删除邮件 setting can
// turn deletes off or make every one a cleanup list. ProposeCleanup makes a
// cleanup list and deletes nothing; GetCleanupList reads one; OpenCleanup
// shows one in Godwit's window, with the mail the program checked, for the
// user to confirm there (ConfirmCleanup and FinalizeDelete are the
// interface's alone). UndoCleanup takes back a batch or some of its mail:
// mail waiting to be deleted for good returns to its folder, a triage change
// is reversed. CleanupBatches and CleanupRecord read the cleanup record. All
// seven see only mail in the access scope: batches and lists with none of it
// answer as missing, and nothing outside it is deleted or restored. None asks
// a host but the account's own mail server, which is not egress (ADR 0071).
// DraftArchivedAnswer writes a draft that answers a mail of the user's archive,
// and reads that mail from the archive's server, audited: only on a program's
// own Godwit (core.Options.Peer, ADR 0078), which the user gave the archive's
// key; anywhere else core refuses it. It sends nothing.
var mcpMethods = map[string]bool{
	"ListAccounts": true, "ListFolders": true, "ListThreads": true, "GetThread": true,
	"ListMessages": true, "GetMessageText": true, "Search": true, "SearchContacts": true, "FindMessagesByMessageID": true,
	"ListDrafts": true, "ListDraftsPage": true, "GetDraft": true, "NewDraft": true, "SaveDraft": true, "OpenDraft": true, "OpenMessage": true,
	"ListIdentities": true, "SetDraftFrom": true,
	"SavedViews": true, "ViewContents": true, "ViewGroupPage": true,
	"RequestMCPSend": true, "SetThreadDeadline": true, "AddAttachmentAt": true,
	"SetDraftOpenPGP": true, "ListSimpleLoginAliases": true, "SetDraftSimpleLoginAlias": true,
	"AgentMailAccounts": true, "AgentMailSend": true, "AgentMailReply": true, "AgentMailForward": true,
	"AgentMailEditDraft": true, "AgentMailDeleteDraft": true,
	"StorageUsage": true, "DeleteMail": true, "ProposeCleanup": true, "GetCleanupList": true, "OpenCleanup": true,
	"UndoCleanup": true, "CleanupBatches": true, "CleanupRecord": true,
	"AttachmentText": true, "SaveAttachmentCopy": true,
	"DraftArchivedAnswer": true,
}

// mcpDraftModes are the NewDraft modes the mcp role may use; forward is not
// one, since it copies (and may download) the source's attachments. A reply
// copies the quoted mail's inline images only when they are already on this
// device: for the mcp role core never downloads them.
var mcpDraftModes = map[string]bool{"new": true, "reply": true, "reply_all": true}

// MCPAllowed reports whether the mcp role may call method with params.
func MCPAllowed(method string, params []json.RawMessage) bool {
	if !mcpMethods[method] {
		return false
	}
	if method == "NewDraft" {
		var mode string
		return len(params) >= 2 && json.Unmarshal(params[1], &mode) == nil && mcpDraftModes[mode]
	}
	if method == "AddAttachmentAt" { // draftID, revision, srcPath, inline
		var inline bool
		return len(params) == 4 && json.Unmarshal(params[3], &inline) == nil
	}
	return true
}
