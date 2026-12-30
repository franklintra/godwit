package mail_test

import (
	"testing"

	"github.com/godwit-email/godwit/core/mail"
)

func TestSignInCode(t *testing.T) {
	for _, tt := range []struct{ name, subject, body, want string }{
		{"leading zero", "Your verification code: 001234", "Expires in 10 minutes.", "001234"},
		{"letters and case", "Sign-in code", "Your code is aB12Cd34", "aB12Cd34"},
		{"letters only", "Verification code: XQWERT", "", "XQWERT"},
		{"Chinese", "登录验证码", "验证码为：012345，5 分钟内有效。", "012345"},
		{"code first", "482913 is your verification code", "", "482913"},
		{"authorization code (Backblaze)", "Acme Authentication", "This Acme Authorization code is required for security purposes.\nAcme Authorization Code: 572238\nCode expires in 20 minutes.", "572238"},
		{"card receipt", "Your receipt from Acme", "Visa •••• 4242\nAuthorization code: 052341\nTotal: $12.00", ""},
		{"reverse card receipt", "Your receipt from Acme", "052341 is your authorization code.", ""},
		{"a bank's licence in a footer (Revolut)", "New device login", "Acme Bank is a credit institution with company number 304580906 and authorisation code LB002119.", ""},
		{"heading", "Your one-time code", "\nAb12Cd\n\nDo not share it.", "Ab12Cd"},
		{"grouped", "Your security code", "123 456", "123456"},
		{"repeated", "验证码：482913", "验证码：482913", "482913"},
		{"ambiguous", "Verification code: 123456", "Verification code: 654321", ""},
		{"ordinary number", "Order 123456", "Total 1000, phone 1234567890", ""},
		{"promotion", "Discount code: SALE2026", "", ""},
		{"link", "Your verification code", "https://example.com/123456", ""},
		{"email address", "Verification code: 123456@example.com", "", ""},
		{"long number", "Verification code: 1234567890123456", "", ""},
		{"long code first", "1234567890123456 is your verification code", "", ""},
		{"lowercase otp", "Your OTP is x7Yz09", "", "x7Yz09"},
		{"prose", "Your verification code expires in 1000 seconds", "", ""},
		{"prose word next line", "Your verification code", "\nIMPORTANT: do not share it", ""},
		{"prose word same line", "Your verification code SECURITY notice", "", ""},
		{"original message", "RE: login", "Thanks!\n-----Original Message-----\nYour verification code: 123456", ""},
		{"outlook header", "RE: login", "Thanks!\n\nFrom: Login <login@example.com>\nSent: Friday\nSubject: code\n\nYour verification code: 123456", ""},
		{"wrote", "Re: login", "Thanks!\n\nOn Fri, Oct 17, 2026 at 10:00 Login wrote:\nYour verification code: 123456", ""},
		{"sender line kept", "Your verification code", "From: Acme Security\nYour verification code: 123456", "123456"},
		{"coupon", "Thanks for your order", "Your code is SAVE20 for 20% off", ""},
		{"coupon with sign-in footer", "Thanks for your order", "Your code is SAVE20 for 20% off\n\nLots of deals inside.\n\nSign in to manage your account", ""},
		{"booking", "Your booking", "Booking confirmation code: AB12CD", ""},
		{"card", "Payment details", "Your card security code: 1234", ""},
		{"security code OTP", "Your security code", "Your security code is 482913", "482913"},
		{"coupon digits short", "Thanks for your order", "Your code is 2026", ""},
		{"confirm email", "Confirm your email", "Your confirmation code: 731904", "731904"},
		{"verified payment", "Your payment was verified", "Your code is SAVE20 for 20% off", ""},
		{"your code at sign-in", "Sign in to Acme", "Your code is 482913", "482913"},
		{"Microsoft one-time code", "你的一次性代码", "我们已收到你要求获得 Microsoft 帐户所用的一次性代码的申请。\n\n你的一次性代码为: 188223", "188223"},
		{"authorization code alone on its line (Mozilla)", "使用 482913 以登录", "您是否登录了 Firefox？\n请确认您的登录活动，以确保账户安全：\nMac 上的 Firefox\n如若是，请使用此授权码：\n482913\n5 分钟内有效。", "482913"},
		{"letters after an authorization code (Mozilla unblock)", "使用 AB12CD34 以登录", "是您在登录吗？\n是的话，这是您所需的授权码：\nAB12CD34\n验证码一小时内有效", "AB12CD34"},
		{"Chinese card receipt", "您的消费凭证", "卡号 **** 4242\n授权码：052341\n金额：¥12.00", ""},
		{"Microsoft single-use code", "Your single-use code", "Your single-use code is: 188223", "188223"},
		{"passcode", "Sign in", "Your passcode is 731904", "731904"},
		{"Traditional (M-Team)", "[M-Team - TP] 驗證碼 856035", "驗證碼: 856035, 20分鐘內有效\n時間: 2026-09-13 15:55:51", "856035"},
		{"activation code (V.PS)", "Your account needs activation", "If asked, your activation code is: r23wb5.", "r23wb5"},
		{"reverse coupon", "Thanks for your order", "SAVE20 is your code for 20% off", ""},
		{"reverse booking", "Your booking", "AB12CD is your confirmation code", ""},
		{"reply subject", "Re: Your verification code: 123456", "Thanks, it worked.", ""},
		{"coupon alone on its line", "Weekend sale", "Use this coupon code at checkout:\n\n123456", ""},
		{"licence key", "Your licence", "Your activation code: XQ12RT", ""},
		{"zh-Hant reply header", "回覆：登入", "謝謝！\n\n於 2026年10月17日 Acme 寫道：\n您的驗證碼為 482913", ""},
		{"zh-Hant reply subject", "回覆：您的驗證碼為 482913", "謝謝！", ""},
		{"quoted", "Re: login", "> Your verification code: 123456", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := mail.SignInCode(tt.subject, tt.body, ""); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSignInCodeFromTextPartWhenHTMLShowsAnImage(t *testing.T) {
	if got := mail.SignInCode("Your verification code", "Your verification code: 482913", `<p>Your verification code:</p><img alt="" src="cid:code">`); got != "482913" {
		t.Fatalf("code from the text part %q", got)
	}
}

func TestSignInCodeExcludesHTMLQuotes(t *testing.T) {
	outlook := `<div>Thanks, it worked.</div><div id="appendonsend"></div><hr><div id="divRplyFwdMsg"><b>From:</b> Login</div><div>Your verification code: 123456</div>`
	if got := mail.SignInCode("RE: Your verification code", "", outlook); got != "" {
		t.Fatalf("Outlook-quoted code %q", got)
	}
	if got := mail.SignInCode("Re: Your verification code", "Your verification code: 123456", `<p>Thanks, the login worked.</p><blockquote>Your verification code: 123456</blockquote>`); got != "" {
		t.Fatalf("quoted code %q", got)
	}
	if got := mail.SignInCode("Your verification code", "Your verification code: 654321\nYour verification code: 123456", `<p>Your verification code: <b>654321</b></p><div class="gmail_quote">Your verification code: 123456</div>`); got != "654321" {
		t.Fatalf("new code outside quote %q", got)
	}
}

func TestGroupCode(t *testing.T) {
	for in, want := range map[string]string{"482913": "482 913", "001234": "001 234", "aB0123": "aB0123", "12345678": "12345678"} {
		if got := mail.GroupCode(in); got != want {
			t.Errorf("GroupCode(%q) = %q, want %q", in, got, want)
		}
	}
}

const idme = `<p>感谢您创建 ID.me Wallet!</p><p>您可以通过单击下面的链接来确认您的电子邮件地址。</p>
<a href="https://account.id.me/confirm/abc">确认您的电子邮件</a><p>请注意：此链接将在 15 分钟后过期。</p>
<p>无法点击此电子邮件中的按钮?</p><p>复制此代码并在浏览器中输入以完成确认。</p><div>118169</div>`

func TestSignInCodeAloneOnItsLine(t *testing.T) {
	if got := mail.SignInCode("欢迎来到 ID.me!", "", idme); got != "118169" {
		t.Fatalf("ID.me code %q", got)
	}
	// Google's French mail: its name stands between the hint and the code.
	google := `<p>Votre code de validation Google est :</p><div style="text-align: center;"><p dir="ltr"><strong style="font-size: 24px;">578152</strong></p></div><p>Ne transférez ce code à aucune autre personne.</p>`
	if got := mail.SignInCode("Code de validation Google", "", google); got != "578152" {
		t.Fatalf("Google code %q", got)
	}
	for _, tt := range []struct{ name, body string }{
		{"no code words above", "Order shipped\n\n482913"},
		{"too short", "Your card code\n\n1234"},
		{"phone-like", "Call this code line\n\n13800138000"},
		{"card receipt", "Approved. Authorization code for your purchase:\n\n052341"},
		{"card receipt, code below", "Authorization code:\n\n052341"},
		{"order number", "Order code:\n\n482913"},
		{"booking reference", "Booking code for your stay:\n\n482 913"},
		{"tracking number", "Your tracking code:\n\n12345678"},
	} {
		if got := mail.SignInCode("Hello", tt.body, ""); got != "" {
			t.Errorf("%s: %q", tt.name, got)
		}
	}
}

// Wordings and shapes of real mails, with other codes.
func TestSignInCodeWordings(t *testing.T) {
	for _, tt := range []struct{ name, subject, body, want string }{
		// French puts a no-break space before a colon, and RE2's \b no word end after "é".
		{"no-break space", "Votre code à usage unique", "Votre code à usage unique est\u00a0: 6008166", "6008166"},
		{"narrow no-break space", "Votre code", "Code de vérification\u202f: 482913", "482913"},
		{"accent before the word's end", "Code de sécurité du compte Acme", "Code de sécurité : 2774373", "2774373"},
		{"zero-width characters", "Your verification code", "Your verification code:\u200b 482\u200c913", "482913"},
		// A hint inside a longer one.
		{"your code, confirmation code", "Code de confirmation", "Votre code de confirmation est prêt.\nVotre code de confirmation est le suivant :\n163976", "163976"},

		// The sender's name in the sentence.
		{"EA", "Votre code de sécurité EA est : 887162", "Bonjour,", "887162"},
		{"Hetzner", "Your Hetzner code is 509105", "Please confirm by entering the following code:\n509105\nIf you did not try to log in, change your password.", "509105"},
		{"Vercel", "462118 is your Vercel log in code", "This code expires in 30 minutes.", "462118"},
		{"four digits first", "5712 is your Acme Login Code", "Just enter the code shown below:\n5712", "5712"},
		{"Facebook", "477107 est votre code de sécurité Facebook", "Pour confirmer votre identité, nous devons vérifier votre adresse e-mail.\n477107\nNe partagez ce code avec personne.", "477107"},
		{"a contract's name", "ACME - Verification Code", "Code de vérification de votre contrat à Acme : 235113", "235113"},
		{"an app's name", "Votre code unique Acme", "Votre code d'accès unique (OTP) pour l'application Acme est 854156", "854156"},
		{"more words", "Impots.gouv.fr – Code de sécurité", "Votre code de sécurité pour vous connecter à votre compte impots.gouv.fr est le suivant :\n869149 Ce code est valable 30 minutes.", "869149"},
		{"valid for", "Votre compte - Code de confirmation", "Veuillez trouver ci-dessous votre code de confirmation à saisir.\nLe code ci-contre est valable pendant 15 minutes : 2681", "2681"},
		{"no word for it", "You need to verify your email address", "Please enter 694158 when prompted on the website.\nThis verification code will expire after 5 minutes.", "694158"},

		// Other shapes than six digits.
		{"Slack", "Code de confirmation Slack\u00a0: G7K-E6F", "Voici votre code de confirmation.\nG7K-E6F", "G7K-E6F"},
		{"Slack, letters alone", "Code de confirmation Slack\u00a0: JFK-ATW", "Voici votre code de confirmation.\nJFK-ATW", "JFK-ATW"},
		{"digits with a dash", "558-118 is your Acme Account code to log in", "", "558118"},
		{"a prefix", "Veuillez valider cette adresse email", "Votre code d'activation Acme est : SC-001819", "SC-001819"},
		{"Steam", "Your Steam account: Access from new computer", "Here is the Steam Guard code you need to login to account alice2004:\n4BN84\nThis email was generated because of a login attempt.", "4BN84"},
		{"Steam, letters alone", "Votre compte Steam : accès depuis un nouvel ordinateur", "Voici le code Steam Guard dont vous avez besoin pour vous connecter au compte alice2004 :\nXTQXM\nCet e-mail vous a été envoyé car une tentative de connexion a été enregistrée.", "XTQXM"},
		{"lower case", "Confirmer l'adresse e-mail", "Veuillez confirmer votre adresse électronique avec le code suivant:\newyb64", "ewyb64"},
		{"four digits", "Compte Acme : confirmation de l'adresse e-mail", "Code d'authentification :\n5516", "5516"},
		{"five digits", "NOLITA Login Code", "Please use the code below to confirm your login for Acme.\n55364", "55364"},
		{"a digit at a time", "Acme", "Le code de sécurité que vous avez demandé est :\n5 9 4 1 9 5", "594195"},
		{"Swisscom", "Code Acme Login", "Veuillez utiliser le code suivant pour confirmer votre adresse e-mail:\n0c3fac", "0c3fac"},

		// Other names for a code.
		{"PIN", "Activate your Acme Digital account now", "Here's the PIN number you need to finalize the creation of your account.\nPIN: 680718", "680718"},
		{"token", "Votre jeton de connexion Acme : 5368515", "Saisissez ce jeton sur la page de vérification :\n5368515", "5368515"},
		{"temporary password", "Your Acme Temporary Password", "Your temporary password is valid for one hour.\n3WQW6NGM", "3WQW6NGM"},
		{"activation code", "Account Activation at Acme Forums", "You will need to enter the following:\nActivation Code: BuXufBN7", "BuXufBN7"},
		{"a language not listed, named in the subject", "Confirmation code for Acme: 5169", "Din 4-siffriga kod är:\n5169", "5169"},

		// Codes for something else.
		{"promotion on its line", "Your 20% off discount code", "Use this code to log in to the sale:\nSUMMER20", ""},
		{"code promo", "Offre exclusive", "Entrez ce code promo pour vous connecter à nos offres :\nECHOS70", ""},
		{"at payment", "De nouveaux restaurants près de chez vous", "Connectez-vous vite !\nEntrez ce code lors du paiement\n46ZPHHXX39", ""},
		{"company number", "New device login", "Acme Bank, siège social : Vilnius. Numéro d'enregistrement : 304580906, code FI : 70700.", ""},
		{"booking", "Your trip confirmation (DFW - SFO)", "Confirmation code: JTECEB\nLog in to manage it.", ""},
		{"Wi-Fi", "Réservé : vos options", "Code Wi-Fi : 2PAVATE4\nConnectez-vous à notre réseau", ""},
		{"ticket number", "[Acme Support] 1709343 - 2fa code lost", "I cannot use my backup code to sign in.", ""},
		{"a year alone", "Sign in to Acme", "Enter the code we sent to your phone.\n2026", ""},
		{"a word alone", "Sign in to Acme", "Enter the code we sent to your phone.\nSTREAM\nThe Stream team", ""},
		{"a word with a dash", "Your verification code", "Your verification code: one-time", ""},
		{"two codes", "Sign in to Acme", "Enter this code to log in:\n28K6B\nor this code to log in:\nPRP63", ""},
		{"reply", "Re: Sign in to Acme", "Enter this code to log in:\n28K6B", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := mail.SignInCode(tt.subject, tt.body, ""); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMeetingPasscode(t *testing.T) {
	for _, tt := range []struct {
		name, body, code string
		want             bool
	}{
		{"Teams", "Microsoft Teams meeting\nMeeting ID: 274 489 473 483 13\nPasscode: 4GR6uC3w", "4GR6uC3w", true},
		{"Zoom", "Join Zoom Meeting\nID: 82276863595\npasscode: 238926", "238926", true},
		{"Zoom, marked up", "ZOOM link 11am-6pm:\nPasscode*:* 717965", "717965", true},
		{"signing in", "Your passcode is 731904", "731904", false},
		{"another code of an invitation", "Meeting ID: 274 489\nPasscode: 4GR6uC3w\nYour login code: 482913", "482913", false},
	} {
		if got := mail.MeetingPasscode(tt.body, "", tt.code); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}
