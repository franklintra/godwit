package simplelogin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClient(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get("Authentication") != "k1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2/aliases":
			page, _ := strconv.Atoi(r.URL.Query().Get("page_id"))
			var out []Alias
			if page < 2 {
				for i := range 20 {
					id := int64(page*20 + i + 1)
					out = append(out, Alias{ID: id, Email: fmt.Sprintf("a%d@sl.example", id), Enabled: true,
						Mailboxes: []AliasMailbox{{ID: 1, Email: "me@example.com"}}})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"aliases": out})
		case "/api/v2/mailboxes":
			fmt.Fprint(w, `{"mailboxes":[{"id":1,"email":"me@example.com","default":true,"verified":true,"nb_alias":40}]}`)
		case "/api/aliases/3/contacts":
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "Bob <bob@example.org>", body["contact"])
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"Please upgrade to create a reverse-alias"}`)
		case "/api/aliases/4/toggle":
			http.Redirect(w, r, "https://elsewhere.example/steal", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/", Key: "k1"}
	ctx := t.Context()

	aliases, err := c.Aliases(ctx)
	require.NoError(t, err)
	assert.Len(t, aliases, 40, "every page until an empty one")
	assert.Equal(t, "GET /api/v2/aliases?page_id=2", seen[len(seen)-1])

	mbs, err := c.Mailboxes(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Mailbox{{ID: 1, Email: "me@example.com", Default: true, Verified: true, Aliases: 40}}, mbs)

	_, err = c.CreateContact(ctx, 3, "Bob <bob@example.org>")
	var apiErr *Error
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, &Error{Status: 403, Message: "Please upgrade to create a reverse-alias"}, apiErr)

	_, err = c.Toggle(ctx, 4)
	require.ErrorAs(t, err, &apiErr, "a redirect is not followed: the key would go with it")
	assert.Equal(t, http.StatusFound, apiErr.Status)

	_, err = (&Client{BaseURL: srv.URL, Key: "wrong"}).Mailboxes(ctx)
	assert.True(t, errors.Is(err, ErrUnauthorized))
}
