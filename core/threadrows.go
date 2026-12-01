package core

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core/store"
)

// threadRowsChunk is how many ids one ThreadRows statement asks for.
const threadRowsChunk = 500

// ThreadRows returns the threads among ids that the view lists, as
// ListThreads lists them: the same rows, newest first, with the same
// summaries. An id the view does not list, or that no longer exists, is
// left out. The interface re-reads the rows a change touched with it
// (Changes) instead of the whole range it has loaded.
func (s *Service) ThreadRows(ctx context.Context, v View, ids []int64) ([]ThreadSummary, error) {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	l, err := s.threadList(ctx, v)
	if err != nil {
		return nil, err
	}
	var out []ThreadSummary
	for chunk := range slices.Chunk(ids, threadRowsChunk) {
		args := make([]any, 0, len(chunk)+len(l.args))
		for _, id := range chunk {
			args = append(args, id)
		}
		// ListThreads's own condition, narrowed to the ids: membership and
		// the summaries follow the same SQL.
		rows, err := s.db.Query(ctx, "SELECT t.id, "+l.subject+", "+l.last+", t.account_id FROM threads t WHERE t.id IN ("+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+") AND "+l.where, append(args, l.args...)...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			out = append(out, ThreadSummary{ID: store.Int(r[0]), AccountID: store.Int(r[3]), Subject: store.Str(r[1]), LastDate: time.Unix(store.Int(r[2]), 0)})
		}
	}
	if err := s.fillThreads(ctx, out, l.only); err != nil {
		return nil, err
	}
	sortThreadRows(out)
	return out, nil
}

// sortThreadRows orders rows as ListThreads does across chunks: newest
// first, then by id, both descending.
func sortThreadRows(rows []ThreadSummary) {
	slices.SortFunc(rows, func(a, b ThreadSummary) int {
		if c := b.LastDate.Unix() - a.LastDate.Unix(); c != 0 {
			if c > 0 {
				return 1
			}
			return -1
		}
		switch {
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		}
		return 0
	})
}
