package mail

import "testing"

func TestAppleRelaySender(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com", "no-reply@shop.example"},
		{`"Food" <noreply_at_t_food_example_m4n5p6q7r8_9a8b7c6d@privaterelay.appleid.com>`, "noreply@t.food.example"},
		{"shipping_at_relay_market_example_z1y2x3w4v5_11223344@PrivateRelay.AppleID.com", "shipping@relay.market.example"},
		{"member_relations_at_email_invest_example_ab12cd34ef_0011aabb@privaterelay.appleid.com", "member_relations@email.invest.example"},
		// The user's own alias at the relay domain stands for nobody.
		{"abcde12345@privaterelay.appleid.com", ""},
		// Not at the relay domain, or not spelled as Apple spells it.
		{"no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@example.com", ""},
		{"no-reply_at_shop_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com", ""},
		{"_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com", ""},
		{"no-reply_at_shop_example@privaterelay.appleid.com", ""},
		{"", ""},
	} {
		if got := AppleRelaySender(tc.in); got != tc.want {
			t.Errorf("AppleRelaySender(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAppleRelayVerified(t *testing.T) {
	from := `"Video" <no-reply_at_service_video_example_q1w2e3r4t5_1a2b3c4d@privaterelay.appleid.com>`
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
		{"not a relay sender", "abcde12345@privaterelay.appleid.com", "mx.google.com; dkim=pass header.i=@privaterelay.appleid.com", false},
	} {
		if got := AppleRelayVerified(tc.from, tc.auth); got != tc.want {
			t.Errorf("%s: AppleRelayVerified = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAppleRelayAlias(t *testing.T) {
	from := "no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com"
	for _, tc := range []struct {
		name   string
		to, cc []string
		want   string
	}{
		{"sign in with apple", []string{"abcde12345@privaterelay.appleid.com"}, nil, "abcde12345@privaterelay.appleid.com"},
		{"hide my email", []string{"Me <quiet.otter_7@icloud.com>"}, nil, "quiet.otter_7@icloud.com"},
		{"in cc", []string{"someone@example.com"}, []string{"abcde12345@privaterelay.appleid.com"}, "abcde12345@privaterelay.appleid.com"},
		{"sender addresses are not aliases", []string{from, "other_at_x_com_abcdef1234_0a1b2c3d@privaterelay.appleid.com"}, nil, ""},
		{"none", []string{"alice@example.com"}, nil, ""},
	} {
		if got := AppleRelayAlias(from, tc.to, tc.cc); got != tc.want {
			t.Errorf("%s: AppleRelayAlias = %q, want %q", tc.name, got, tc.want)
		}
	}
}
