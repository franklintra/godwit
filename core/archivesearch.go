package core

import (
	"context"
	"errors"
	"time"
)

// The user's mail archive on their own server (msgvault behind godwit-archive),
// searched only when they ask (ADR 0075): it holds mail this device never had.

// ArchiveServer is where the archive answers.
type ArchiveServer struct {
	URL    string // https://…
	Key    string `json:",omitempty"` // write-only: the bearer key, kept in the keychain
	KeySet bool
}

// ArchiveQuery is a search of the archive. Text is searched by words and by
// meaning; the rest narrows it. Text or From is required.
type ArchiveQuery struct {
	Text           string
	From           string // an address
	Account        string // one of the user's addresses, "" for all
	Since, Until   time.Time
	HasAttachments bool
	Offset         int
}

// ArchiveHit is one mail found.
type ArchiveHit struct {
	ID             int64 // the archive's
	Local          int64 // the same mail here (by Message-ID), 0 for none: open that one
	LocalThread    int64
	MessageID      string
	Account        string
	Subject        string
	From, FromName string
	Snippet        string
	Date           time.Time
	HasAttachments bool
}

// ArchivePage is a page of hits, best first. Meaning is false when the archive
// could only search by words.
type ArchivePage struct {
	Hits    []ArchiveHit
	Next    int // the offset of the next page, 0 for none
	Meaning bool
}

// ArchivedMail is one mail of the archive, its HTML sanitized as a synced one's.
type ArchivedMail struct {
	ArchiveHit
	To, Cc      []string
	HTML, Text  string
	Attachments []ArchivedFile
}

// ArchivedFile is an attachment of an ArchivedMail.
type ArchivedFile struct {
	ID, Name, ContentType string
	Size                  int64
}

var errNextTODO = errors.New("not implemented")

// GetArchiveServer is the archive this device knows, zero for none.
func (s *Service) GetArchiveServer(ctx context.Context) (ArchiveServer, error) {
	return ArchiveServer{}, errNextTODO
}

// SetArchiveServer checks and saves the archive; a zero one forgets it.
func (s *Service) SetArchiveServer(ctx context.Context, a ArchiveServer) error { return errNextTODO }

// SearchArchive asks the archive.
func (s *Service) SearchArchive(ctx context.Context, q ArchiveQuery) (ArchivePage, error) {
	return ArchivePage{}, errNextTODO
}

// GetArchivedMail reads one mail of the archive. Nothing of it is stored here.
func (s *Service) GetArchivedMail(ctx context.Context, id int64) (ArchivedMail, error) {
	return ArchivedMail{}, errNextTODO
}

// ArchivedAttachment downloads an attachment into the cache and returns its path.
func (s *Service) ArchivedAttachment(ctx context.Context, id int64, file string) (string, error) {
	return "", errNextTODO
}

// AnswerArchived makes a draft that answers an archived mail: mode is
// "reply", "reply_all" or "forward", as NewDraft's.
func (s *Service) AnswerArchived(ctx context.Context, id int64, mode string) (Draft, error) {
	return Draft{}, errNextTODO
}
