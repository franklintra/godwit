package mail

import "testing"

func TestAppleRelaySender(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"no-reply_at_todoist_com_gnszr46rjf_c81028d0@privaterelay.appleid.com", "no-reply@todoist.com"},
		{`"Deliveroo" <noreply_at_t_deliveroo_com_5hscqdgwz6_9207ea79@privaterelay.appleid.com>`, "noreply@t.deliveroo.com"},
		{"shipping_at_relay_vinted_com_bx74kxjvdc_66647c97@PrivateRelay.AppleID.com", "shipping@relay.vinted.com"},
		{"member_relations_at_email_crowdstreet_com_ab12cd34ef_0011aabb@privaterelay.appleid.com", "member_relations@email.crowdstreet.com"},
		// The user's own alias at the relay domain stands for nobody.
		{"be7xq2kz9p@privaterelay.appleid.com", ""},
		// Not at the relay domain, or not spelled as Apple spells it.
		{"no-reply_at_todoist_com_gnszr46rjf_c81028d0@example.com", ""},
		{"no-reply_at_todoist_gnszr46rjf_c81028d0@privaterelay.appleid.com", ""},
		{"_at_todoist_com_gnszr46rjf_c81028d0@privaterelay.appleid.com", ""},
		{"no-reply_at_todoist_com@privaterelay.appleid.com", ""},
		{"", ""},
	} {
		if got := AppleRelaySender(tc.in); got != tc.want {
			t.Errorf("AppleRelaySender(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAppleRelayVerified(t *testing.T) {
	from := `"TikTok" <no-reply_at_service_tiktok_com_beir7ghh88_1a2b3c4d@privaterelay.appleid.com>`
	for _, tc := range []struct {
		name, from, auth string
		want             bool
	}{
		{"Apple signed", from, "mx.google.com; dkim=pass header.i=@privaterelay.appleid.com header.s=prv2019; spf=pass smtp.mailfrom=privaterelay.appleid.com; dmarc=pass header.from=privaterelay.appleid.com", true},
		{"DMARC alone", from, "mx.google.com; dmarc=pass header.from=privaterelay.appleid.com", true},
		{"a brand's name does not matter", `"PayPal" <service_at_paypal_com_abcdef1234_0a1b2c3d@privaterelay.appleid.com>`, "mx.google.com; dkim=pass header.d=privaterelay.appleid.com", true},
		{"another domain signed", from, "mx.google.com; dkim=pass header.i=@evil.example; spf=pass", false},
		{"signature failed", from, "mx.google.com; dkim=fail header.i=@privaterelay.appleid.com; dmarc=pass header.from=privaterelay.appleid.com", false},
		{"DMARC failed", from, "mx.google.com; dkim=pass header.i=@privaterelay.appleid.com; dmarc=fail header.from=privaterelay.appleid.com", false},
		{"no results", from, "", false},
		{"not a relay sender", "be7xq2kz9p@privaterelay.appleid.com", "mx.google.com; dkim=pass header.i=@privaterelay.appleid.com", false},
	} {
		if got := AppleRelayVerified(tc.from, tc.auth); got != tc.want {
			t.Errorf("%s: AppleRelayVerified = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAppleRelayAlias(t *testing.T) {
	from := "no-reply_at_todoist_com_gnszr46rjf_c81028d0@privaterelay.appleid.com"
	for _, tc := range []struct {
		name   string
		to, cc []string
		want   string
	}{
		{"sign in with apple", []string{"be7xq2kz9p@privaterelay.appleid.com"}, nil, "be7xq2kz9p@privaterelay.appleid.com"},
		{"hide my email", []string{"Me <quiet.fox_42@icloud.com>"}, nil, "quiet.fox_42@icloud.com"},
		{"in cc", []string{"someone@example.com"}, []string{"be7xq2kz9p@privaterelay.appleid.com"}, "be7xq2kz9p@privaterelay.appleid.com"},
		{"sender addresses are not aliases", []string{from, "other_at_x_com_abcdef1234_0a1b2c3d@privaterelay.appleid.com"}, nil, ""},
		{"none", []string{"franklin@gmail.com"}, nil, ""},
	} {
		if got := AppleRelayAlias(from, tc.to, tc.cc); got != tc.want {
			t.Errorf("%s: AppleRelayAlias = %q, want %q", tc.name, got, tc.want)
		}
	}
}
