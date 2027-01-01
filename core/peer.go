package core

// The Godwit of a program (Options.Peer, ADR 0078): Hermes's, on the user's
// server. It has the accounts' names, the signatures and the drafts from the
// Godwit account, and no way to reach a mail server: it writes drafts, and the
// user reads and sends them on a device of his.

import (
	"context"
	"errors"
	"net/url"
)

// ErrPeer refuses what only a Godwit of the user's does: a mail leaves from
// his devices alone.
var ErrPeer = errors.New("this Godwit belongs to a program: it writes drafts, and the user sends them from a device")

// ErrPeerOnly refuses a program's own call (DraftArchivedAnswer) elsewhere.
var ErrPeerOnly = errors.New("only a program's own Godwit does this")

// ErrArchiveMessageID: this archive finds no mail by its Message-ID.
var ErrArchiveMessageID = errors.New("the archive cannot find mail by its Message-ID: give the mail's id in the archive")

// ArchivedAnswer is a mail of the user's archive that a program answers, by
// its id there or by its Message-ID, and how: "reply", "reply_all" or
// "forward".
type ArchivedAnswer struct {
	ArchiveID int64
	MessageID string
	Mode      string
}

// DraftArchivedAnswer writes the draft that answers a mail of the user's
// archive (ADR 0075), as AnswerArchived does for him: addressed, quoted and
// signed. It reads that mail from the archive's server, audited, and sends
// nothing. ErrPeerOnly: on the user's own devices nothing asks the archive
// without his click.
func (s *Service) DraftArchivedAnswer(ctx context.Context, in ArchivedAnswer) (Draft, error) {
	if !s.opts.Peer {
		return Draft{}, ErrPeerOnly
	}
	if s.accessScope(ctx) != nil {
		return Draft{}, ErrAgentMailScoped // the archive holds every account's mail
	}
	id := in.ArchiveID
	if id == 0 {
		var err error
		if id, err = s.archivedByMessageID(ctx, in.MessageID); err != nil {
			return Draft{}, err
		}
	}
	return s.AnswerArchived(ctx, id, in.Mode)
}

// archivedByMessageID is the archive's id of the mail with this Message-ID.
func (s *Service) archivedByMessageID(ctx context.Context, messageID string) (int64, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return 0, err
	}
	defer end()
	mid := NormalizeMessageID(messageID)
	if !validMessageID(mid) {
		return 0, ErrArchiveQuery
	}
	a, err := s.askArchive(ctx, "DraftArchivedAnswer")
	if err != nil {
		return 0, err
	}
	var page struct {
		Hits []archiveHit `json:"hits"`
	}
	err = s.archiveJSON(ctx, a, "/v1/search", url.Values{"messageID": {mid}}, archiveTimeout, archivePageBytes, &page)
	if errors.Is(err, errArchiveRefused) {
		return 0, ErrArchiveMessageID
	}
	if err != nil {
		return 0, err
	}
	for _, h := range page.Hits {
		if hit := h.hit(); NormalizeMessageID(hit.MessageID) == mid && hit.ID > 0 {
			return hit.ID, nil
		}
	}
	return 0, ErrArchiveGone
}
