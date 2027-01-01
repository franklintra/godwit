// Package i18n shares MyGo's message catalogs with the native UI and pages.
package i18n

import (
	"encoding/json"
	"io/fs"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	mygoi18n "github.com/egoist/mygo/i18n"
)

// goos is a var so tests can pose as another platform.
var goos = runtime.GOOS

var (
	winKeychainZhHans = strings.NewReplacer("系统钥匙串", "系统凭据管理器", "钥匙串", "凭据管理器")
	winKeychainZhHant = strings.NewReplacer("系統鑰匙圈", "系統認證管理員", "鑰匙圈", "認證管理員")
	winKeychainEn     = strings.NewReplacer("system keychain", "Windows Credential Manager", "Keychain", "Credential Manager", "keychain", "Credential Manager")
	linKeychainZhHans = strings.NewReplacer("系统钥匙串", "系统密钥环", "钥匙串", "密钥环")
	linKeychainZhHant = strings.NewReplacer("系統鑰匙圈", "系統金鑰環", "鑰匙圈", "金鑰環")
	linKeychainEn     = strings.NewReplacer("system keychain", "system keyring", "Keychain", "Keyring", "keychain", "keyring")
)

// localizePlatform adapts OS-specific store names (keychain on macOS,
// Credential Manager on Windows, keyring on Linux) without duplicating keys.
func localizePlatform(lang, s string) string {
	switch goos {
	case "windows":
		switch lang {
		case "zh-Hans":
			return winKeychainZhHans.Replace(s)
		case "zh-Hant":
			return winKeychainZhHant.Replace(s)
		case "en":
			return winKeychainEn.Replace(s)
		}
	case "linux":
		switch lang {
		case "zh-Hans":
			return linKeychainZhHans.Replace(s)
		case "zh-Hant":
			return linKeychainZhHant.Replace(s)
		case "en":
			return linKeychainEn.Replace(s)
		}
	}
	return s
}

var lang, locale atomic.Value
var messageKey = strings.NewReplacer(".", "_", "-", "_")

func init() { lang.Store("zh-Hans"); locale.Store("zh-Hans") }

// Match returns the catalog language best matching tag (or "en") and accepts
// MyGo's pseudo locales for layout checks.
func Match(tag string) string {
	tag = mygoi18n.Normalize(tag)
	switch {
	case mygoi18n.IsPseudo(tag):
		return tag
	case mygoi18n.Match([]string{tag}, Catalog.Languages()) != "":
		return mygoi18n.Match([]string{tag}, Catalog.Languages())
	case strings.HasPrefix(tag, "zh"):
		return "zh-Hans"
	default:
		return "en"
	}
}

// SetLanguage selects the catalog language best matching tag (or "en") and
// accepts MyGo's pseudo locales for layout checks.
func SetLanguage(tag string) {
	locale.Store(mygoi18n.Normalize(tag))
	lang.Store(Match(tag))
}

func Language() string { return lang.Load().(string) }

// Locale is the tag SetLanguage was given, normalized: the interface
// language with its region ("en-GB"), as the dates in it are written.
func Locale() string { return locale.Load().(string) }

// T retains the dotted keys used by dynamic menus and settings indexes.
func T(key string) string { return Tf(key) }

// Tf formats positional callers through the catalog's named ICU arguments.
func Tf(key string, args ...any) string { return TfIn(Language(), key, args...) }

// TfIn is Tf in lang, whatever the UI's language, for text that leaves for
// someone else or for a device with a language of its own.
func TfIn(lang, key string, args ...any) string {
	k := messageKey.Replace(key)
	if _, _, ok := Catalog.Message(lang, k); !ok {
		return key
	}
	var values map[string]any
	if len(args) > 0 {
		values = make(map[string]any, len(args))
		for i, v := range args {
			values["arg"+strconv.Itoa(i+1)] = v
		}
	}
	// The platform wording adapts Godwit's text, never a caller's value (an
	// address, a subject): strings go in as stand-ins and come back after.
	var back []string
	for name, v := range values {
		if s, ok := v.(string); ok {
			mark := "\uE000" + name + "\uE001"
			values[name] = mark
			back = append(back, mark, s)
		}
	}
	s := localizePlatform(lang, Catalog.Format(lang, k, values))
	if len(back) > 0 {
		s = strings.NewReplacer(back...).Replace(s)
	}
	return s
}

// TIn is T in lang, whatever the UI's language, for text a model reads.
func TIn(lang, key string) string {
	k := messageKey.Replace(key)
	if _, _, ok := Catalog.Message(lang, k); !ok {
		return key
	}
	return localizePlatform(lang, Catalog.Format(lang, k, nil))
}

// Plural uses the language's ICU plural rules.
func Plural(key string, n int) string { return Tf(key, n) }

// FormatDate is FormatDateIn in the locale SetLanguage was given, which keeps
// the region the catalog match drops (en-GB is "en" for T, day-first here).
func FormatDate(t, now time.Time) string {
	return FormatDateIn(t, now, locale.Load().(string))
}

// FormatDateIn is t's numeric date in lang (CLDR short date, Md / yMd), in
// now's zone, without the year in now's year: "01.10." / "01.10.2025" (de).
func FormatDateIn(t, now time.Time, lang string) string {
	t = t.In(now.Location())
	l := dateLayout(lang)
	if t.Year() == now.Year() {
		return t.Format(l[0])
	}
	return t.Format(l[1])
}

var region atomic.Value // mygoi18n.Region

// SetRegion records the system's regional formats (mygo.App.Region), whose
// hour cycle FormatTime follows.
func SetRegion(r mygoi18n.Region) { region.Store(r) }

// FormatTime is t's hour and minute in t's own zone, in the system's hour
// cycle: "15:04", or in 12 hours the interface language's "3:04 PM",
// "下午3:04". Until SetRegion says 12 (tests, the headless backend) it is 24.
func FormatTime(t time.Time) string {
	r, _ := region.Load().(mygoi18n.Region)
	return formatTimeIn(t, Locale(), r)
}

func formatTimeIn(t time.Time, lang string, r mygoi18n.Region) string {
	if r.HourCycle != 12 {
		return t.Format("15:04")
	}
	return mygoi18n.FormatDate(r.FormatLocale(lang), t, mygoi18n.DateOptions{Skeleton: "jm"})
}

// DateRange writes start to end in words, in start's zone, with the fields
// of a CLDR skeleton ("yMMMMEEEEdjm"), in the interface's language and the
// system's hour cycle: "jeudi 14 janvier 2027, 14:00 – 15:00". One time is
// written once.
func DateRange(start, end time.Time, skeleton string) string {
	r, _ := region.Load().(mygoi18n.Region)
	o := mygoi18n.DateOptions{Skeleton: skeleton, HourCycle: 24} // as FormatTime
	if r.HourCycle == 12 {
		o.HourCycle = 12
	}
	if !end.After(start) {
		return mygoi18n.FormatDate(Locale(), start, o)
	}
	return mygoi18n.FormatDateRange(Locale(), start, end, o)
}

// FullDate is FullDateIn in the locale SetLanguage was given.
func FullDate(t time.Time) string { return FullDateIn(t, locale.Load().(string)) }

// FullDateIn is t's numeric date with the year in lang, in t's own zone.
func FullDateIn(t time.Time, lang string) string { return t.Format(dateLayout(lang)[1]) }

// dateLayouts are the time layouts of a date without and with the year, by base language.
var dateLayouts = map[string][2]string{
	"de": {"02.01.", "02.01.2006"},
	"fr": {"02/01", "02/01/2006"},
	"es": {"02/01", "02/01/2006"},
	"it": {"02/01", "02/01/2006"},
	"pt": {"02/01", "02/01/2006"},
	"vi": {"02/01", "02/01/2006"},
	"nl": {"02-01", "02-01-2006"},
	"pl": {"02.01", "02.01.2006"},
	"ru": {"02.01", "02.01.2006"},
	"tr": {"02.01", "02.01.2006"},
	"ko": {"1. 2.", "2006. 1. 2."},
	"zh": {"1/02", "2006/01/02"},
	"ja": {"1/02", "2006/01/02"},
	"en": {"1/02", "1/02/2006"},
}

func dateLayout(lang string) [2]string {
	base, region, _ := strings.Cut(strings.ToLower(strings.TrimSpace(lang)), "-")
	if base == "en" && (region == "gb" || region == "ie" || region == "au" || region == "nz") {
		return dateLayouts["fr"]
	}
	if l, ok := dateLayouts[base]; ok {
		return l
	}
	return dateLayouts["en"]
}

// Keys returns the source catalog's message keys.
func Keys() []string {
	data, err := fs.ReadFile(files, "en.json") // files is embed.FS in dev, *zip.Reader in mygo build
	if err != nil {
		panic(err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		panic(err)
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		if !strings.HasPrefix(k, "@") {
			keys = append(keys, k)
		}
	}
	return keys
}
