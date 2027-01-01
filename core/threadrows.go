package core

import (
	"cmp"
	"context"
	"errors"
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
	var out []ThreadSummary
	for start := 0; start < len(ids); start += threadRowsChunk {
		chunk := ids[start:min(start+threadRowsChunk, len(ids))]
		q, args, err := s.threadRowsQuery(ctx, v, chunk)
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Values {
			out = append(out, ThreadSummary{ID: store.Int(r[0]), AccountID: store.Int(r[3]), Subject: store.Str(r[1]), LastDate: time.Unix(store.Int(r[2]), 0)})
		}
	}
	if err := s.fillThreads(ctx, out, s.accessScope(ctx).messages("m")); err != nil {
		return nil, err
	}
	if v == SnoozedView {
		slices.SortFunc(out, func(a, b ThreadSummary) int {
			return cmp.Or(a.SnoozedUntil.Compare(b.SnoozedUntil), cmp.Compare(a.ID, b.ID))
		})
		return out, nil
	}
	sortThreadRows(out)
	return out, nil
}

// threadRowsQuery is ListThreads's query (threadsQuery, first page)
// narrowed to ids: membership and order follow the same SQL.
func (s *Service) threadRowsQuery(ctx context.Context, v View, ids []int64) (string, []any, error) {
	lq, err := s.listCond(ctx, v)
	if err != nil {
		return "", nil, err
	}
	sc := s.accessScope(ctx)
	q, args, err := threadsQuery(lq, v, sc, "", len(ids))
	if err != nil {
		return "", nil, err
	}
	head := threadsSelect(sc)
	if !strings.HasPrefix(q, head) {
		return "", nil, errors.New("thread rows: unexpected list query")
	}
	in := make([]any, 0, len(ids)+len(args))
	for _, id := range ids {
		in = append(in, id)
	}
	q = head + "t.id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ") AND " + strings.TrimPrefix(q, head)
	return q, append(in, args...), nil
}

// sortThreadRows orders rows as ListThreads does across chunks: newest
// first, then by id, both descending.
func sortThreadRows(rows []ThreadSummary) {
	order := func(a, b ThreadSummary) int {
		switch {
		case a.LastDate.Unix() != b.LastDate.Unix():
			if a.LastDate.Unix() > b.LastDate.Unix() {
				return -1
			}
			return 1
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		}
		return 0
	}
	slices.SortFunc(rows, order)
}
