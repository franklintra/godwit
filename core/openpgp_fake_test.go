package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/internal/gpg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fingerprints of the fake gpg's keys.
const (
	fakeAliceFpr = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fakeBobFpr   = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	// Mallory's key: the user certified her own user ID, and she added
	// one with her boss's address that no one vouches for.
	fakeMalloryFpr = "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
)

// fakeGPG puts on PATH a gpg that answers as a keyring with Alice's secret
// key and Bob's valid public key (bob@example.org), and returns the file
// each run's arguments are written to. It tests what Godwit asks of gpg on
// machines without one; gpgtest covers what a real gpg does.
func fakeGPG(t *testing.T) (log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake gpg is a shell script")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "args")
	script := `#!/bin/sh
echo "$@" >> '` + log + `'
case "$*" in
*--version*) echo "gpg (GnuPG) 2.4.0" ;;
*--list-secret-keys*)
	echo "sec:u:255:22:AAAAAAAAAAAAAAAA:1700000000:::u:::scESC:::+:::ed25519:::0:"
	echo "fpr:::::::::` + fakeAliceFpr + `:"
	echo "uid:u::::1700000000::A::Alice <alice@example.com>::::::::::0:" ;;
*--list-keys*)
	case "$*" in *` + fakeMalloryFpr + `*)
		echo "pub:f:255:22:CCCCCCCCCCCCCCCC:1700000000:::-:::scESC::::::ed25519:::0:"
		echo "fpr:::::::::` + fakeMalloryFpr + `:"
		echo "uid:-::::1700000000::C::Boss <boss@example.org>::::::::::0:"
		echo "uid:f::::1700000000::D::Mallory <mallory@example.org>::::::::::0:"
		exit 0 ;;
	esac
	case "$*" in *bob@example.org*)
		echo "pub:f:255:22:BBBBBBBBBBBBBBBB:1700000000:::f:::scESC::::::ed25519:::0:"
		echo "fpr:::::::::` + fakeBobFpr + `:"
		echo "uid:f::::1700000000::B::Bob <bob@example.org>::::::::::0:"
		exit 0 ;;
	esac
	exit 2 ;;
*--encrypt*)
	cat > /dev/null
	echo "-----BEGIN PGP MESSAGE-----"; echo; echo "ZmFrZQ=="; echo "-----END PGP MESSAGE-----" ;;
*--detach-sign*)
	cat > /dev/null
	echo "[GNUPG:] SIG_CREATED D 22 8 00 1700000000 ` + fakeAliceFpr + `" >&2
	echo "-----BEGIN PGP SIGNATURE-----"; echo; echo "ZmFrZQ=="; echo "-----END PGP SIGNATURE-----" ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gpg"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")) // its own gpg first
	return log
}

// A new mail from a SimpleLogin alias is encrypted to the keys of the
// recipients the user wrote to, as the composer checked them, not looked up
// for the reverse aliases it leaves to, which have none: auto would
// otherwise send it unencrypted while the composer said it would encrypt.
func TestOpenPGPEncryptsFromSimpleLoginAlias(t *testing.T) {
	log := fakeGPG(t)
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	_, err := e.s.SetAccountOpenPGP(bg, e.acc.ID, AccountOpenPGP{Key: fakeAliceFpr, EncryptWhenPossible: true})
	require.NoError(t, err)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"Bob <bob@example.org>"}, "hello", "<p>the secret</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	require.Equal(t, OpenPGPEncryptAuto, d.OpenPGP.Encrypt)
	keys, err := e.s.OpenPGPRecipientKeys(bg, d.To)
	require.NoError(t, err)
	require.Equal(t, fakeBobFpr, keys[0].Key, "the composer shows it encrypted")

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, []string{simplelogintest.ReverseAlias(shop, "bob@example.org")}, got[0].To)
	assert.Contains(t, string(got[0].Data), "multipart/encrypted")
	assert.NotContains(t, string(got[0].Data), "the secret")
	args, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(args), "--recipient "+fakeBobFpr)
}

// A good signature by a key the user's trust model vouches for through one
// user ID does not verify mail from the address of another, unvouched one:
// anyone can add a user ID with any address to their own key.
func TestOpenPGPVerifiedNeedsTheSendersUserID(t *testing.T) {
	log := fakeGPG(t)
	g := &gpg.GPG{Path: filepath.Join(filepath.Dir(log), "gpg")}
	r := gpg.Result{Signatures: []gpg.Signature{{Status: gpg.SigGood, KeyID: "CCCCCCCCCCCCCCCC", UserID: "Boss <boss@example.org>",
		Fingerprint: fakeMalloryFpr, PrimaryFingerprint: fakeMalloryFpr, Trust: gpg.TrustFully, TrustModel: "pgp"}}}
	s := &Service{}
	v := s.signatureView(context.Background(), g, r, nil, "boss@example.org")
	assert.Equal(t, OpenPGPUnverified, v.Status)
	assert.True(t, v.MatchesSender, "the key has the address, unvouched")
	v = s.signatureView(context.Background(), g, r, nil, "mallory@example.org")
	assert.Equal(t, OpenPGPVerified, v.Status, "the user ID the user certified")
}
