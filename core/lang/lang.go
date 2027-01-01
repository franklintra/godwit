// Package lang says which languages a text is written in, on the device: no
// model, no network. It counts each language's common words (words.txt) and
// letters. Scripts that one language writes say it by themselves.
//
// It answers only when it is sure: a wrong answer offers to translate mail
// that the user reads, which is worse than no offer.
package lang

import (
	_ "embed"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// words.txt has a line for each language: its tag, then its common words in
// lower case. An elided word keeps its apostrophe ("l'", "don'"). A word that
// two languages share is in both lines, so it does not count for either.
// The words are the most frequent ones of Tatoeba's sentences (tatoeba.org,
// CC BY 2.0 FR), with the vocabulary of mail added by hand. English and
// French have more words than the others, so that they are missed less.
//
//go:embed words.txt
var wordList string

// endings.txt has, in the same way, how words past the common ones often end
// in a language: their last three letters. They weigh less than a word, and
// find the languages that build their words long, as Finnish and Turkish do.
//
//go:embed endings.txt
var endingList string

// letters are the letters past a-z that each language of the Latin script
// writes, and all those of the others. A word with a letter that a language
// does not have counts against it.
var letters = map[string]string{
	"en": "éï", "fr": "àâæçéèêëîïôœùûüÿ", "de": "äöüß", "nl": "áèéëïíóöüú", "es": "áéíñóúü", "pt": "áâãàçéêíóôõú", "it": "àèéìíîòóùú",
	"ca": "àçéèíïóòúü", "ro": "ăâîșțşţ", "da": "æøåéä", "no": "æøåéòôê", "sv": "åäöé", "is": "áðéíóúýþæö", "fi": "äöå", "et": "äöõüšž",
	"hu": "áéíóöőúüű", "cs": "áčďéěíňóřšťúůýž", "sk": "áäčďéíĺľňóôŕšťúýž", "pl": "ąćęłńóśźż", "hr": "čćđšž", "sr-Latn": "čćđšž", "sl": "čšž",
	"lt": "ąčęėįšųūž", "lv": "āčēģīķļņšūž", "tr": "âçğıîöşüûi̇", "id": "é", "ms": "é",
	"vi": "àáâãèéêìíòóôõùúýăđĩũơưạảấầẩẫậắằẳẵặẹẻẽếềểễệỉịọỏốồổỗộớờởỡợụủứừửữựỳỵỷỹ",
	"ru": "абвгдеёжзийклмнопрстуфхцчшщъыьэюя", "uk": "абвгґдеєжзиіїйклмнопрстуфхцчшщьюя", "be": "абвгдеёжзійклмнопрстуўфхцчшыьэюя",
	"bg": "абвгдежзийклмнопрстуфхцчшщъьюя", "sr": "абвгдђежзијклљмнњопрстћуфхцчџш", "mk": "абвгдѓежзѕијклљмнњопрстќуфхцчџш",
	"ar": "ءآأؤإئابةتثجحخدذرزسشصضطظعغفقكلمنهوىي", "fa": "ءآأؤئابپتثجچحخدذرزژسشصضطظعغفقکگلمنوهی", "ur": "ءآأؤئابپتٹثجچحخدڈذرڑزژسشصضطظعغفقکگلمنںوہھءیےۓۂ",
}

// scripts are those one language writes, or nearly only one in mail. wide
// ones put no space between words: two or so of their letters are a word.
var scripts = []struct {
	table *unicode.RangeTable
	lang  string
	wide  bool
}{
	{unicode.Hangul, "ko", false}, {unicode.Greek, "el", false}, {unicode.Hebrew, "he", false}, {unicode.Thai, "th", true},
	{unicode.Armenian, "hy", false}, {unicode.Georgian, "ka", false}, {unicode.Bengali, "bn", false}, {unicode.Tamil, "ta", false},
	{unicode.Telugu, "te", false}, {unicode.Gujarati, "gu", false}, {unicode.Kannada, "kn", false}, {unicode.Malayalam, "ml", false},
	{unicode.Gurmukhi, "pa", false}, {unicode.Sinhala, "si", false}, {unicode.Khmer, "km", true}, {unicode.Lao, "lo", true}, {unicode.Myanmar, "my", true},
}

// simplified and traditional are common characters that only one of the two
// ways to write Chinese has.
const (
	simplified  = "们这个来时说会对国过还没为样么问间关开学发现见长门书车东马鸟鱼语读谢请让认识话该谁课词议记许论设证评详误调谈订单账户号电脑网络邮寄货贵费资质买卖卖价钱银铁钟错键锁两严丧丰临举义乌乐习乡争亏亿仅从仓仪优伙传伤伦伟侧侨债倾偿儿兑党兰兴养兽内冈册写军农冯冲决况冻净凉减凑凤凯击划刘则刚创删别剂剑剧劝办务动励劳势勋华协单卢卫厂厅历厉压厌县参双变叙叶号吗听启员咏响哑哗唤喷团园围图圆圣场坏块坚坛坝坟坠垒垦垫墙壮声壳处备复够头夹夺奋奖妆妇妈孙宁宝实宠审宪宫宽宾寝寻导寿将尔尘尝尽层属岁岂岗岛岭币帅师帐帘带帮广庄庆库应庙庞废张弹强归录彻径御忆忧怀态怜总恋恳恶悬惊惧惩惯愤愿戏战扑执扩扫扬扰抚抛抢护报担拟拥择挂挡挣挥损换据"
	traditional = "們這個來時說會對國過還沒為樣麼問間關開學發現見長門書車東馬鳥魚語讀謝請讓認識話該誰課詞議記許論設證評詳誤調談訂單賬戶號電腦網絡郵寄貨貴費資質買賣價錢銀鐵鐘錯鍵鎖兩嚴喪豐臨舉義烏樂習鄉爭虧億僅從倉儀優夥傳傷倫偉側僑債傾償兒兌黨蘭興養獸內岡冊寫軍農馮衝決況凍淨涼減湊鳳凱擊劃劉則剛創刪別劑劍劇勸辦務動勵勞勢勳華協盧衛廠廳歷厲壓厭縣參雙變敘葉嗎聽啟員詠響啞嘩喚噴團園圍圖圓聖場壞塊堅壇壩墳墜壘墾墊牆壯聲殼處備復夠頭夾奪奮獎妝婦媽孫寧寶實寵審憲宮寬賓寢尋導壽將爾塵嘗盡層屬歲豈崗島嶺幣帥師帳簾帶幫廣莊慶庫應廟龐廢張彈強歸錄徹徑禦憶憂懷態憐總戀懇惡懸驚懼懲慣憤願戲戰撲執擴掃揚擾撫拋搶護報擔擬擁擇掛擋掙揮損換據紀錄"
)

const maxLangs = 64 // of words.txt: a set of them is a uint64

// tables are words.txt and letters, by word and by letter: the set of the
// languages that have it, their tags in tags.
type tables struct {
	tags    []string
	twins   [][2]int // as indexes of tags
	words   map[string]uint64
	endings map[string]uint64
	letters map[rune]uint64
	han     map[rune]bool // only simplified: true; only traditional: false
}

var load = sync.OnceValue(func() *tables {
	t := &tables{words: map[string]uint64{}, endings: map[string]uint64{}, letters: map[rune]uint64{}, han: map[rune]bool{}}
	for line := range strings.Lines(wordList) {
		tag, words, _ := strings.Cut(strings.TrimSpace(line), ": ")
		bit := uint64(1) << len(t.tags)
		t.tags = append(t.tags, tag)
		for w := range strings.FieldsSeq(words) {
			t.words[w] |= bit
			if plain := unaccented(w, tag); plain != w && len(plain) > 2 { // many write without accents
				t.words[plain] |= bit
			}
		}
		for _, r := range letters[tag] {
			t.letters[r] |= bit
		}
	}
	for line := range strings.Lines(endingList) {
		tag, ends, _ := strings.Cut(strings.TrimSpace(line), ": ")
		for e := range strings.FieldsSeq(ends) {
			t.endings[e] |= uint64(1) << slices.Index(t.tags, tag)
		}
	}
	for _, p := range twins {
		t.twins = append(t.twins, [2]int{slices.Index(t.tags, p[0]), slices.Index(t.tags, p[1])})
	}
	for _, r := range simplified {
		t.han[r] = true
	}
	for _, r := range traditional {
		if t.han[r] {
			delete(t.han, r) // both write it
		} else {
			t.han[r] = false
		}
	}
	return t
})

var (
	unaccent = strings.NewReplacer("ł", "l", "ø", "o", "đ", "d", "ß", "ss", "æ", "ae", "œ", "oe", "ı", "i", "þ", "th", "ð", "d")
	umlauts  = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")
)

// unaccented is w as people write it on a keyboard without its accents. A
// Vietnamese word without them is no longer that word.
func unaccented(w, tag string) string {
	switch {
	case tag == "vi" || w[0] >= utf8.RuneSelf && !unicode.Is(unicode.Latin, []rune(w)[0]):
		return w
	case tag == "de":
		return umlauts.Replace(w)
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(unaccent.Replace(w)))
}

// tally is what the words of a part of the text say.
type tally struct {
	score [maxLangs]float32 // by language: its words, less those it cannot write
	words float32           // how many were counted
}

func (t *tally) add(o *tally) {
	t.words += o.words
	for i, s := range o.score {
		t.score[i] += s
	}
}

// best is the language the tally is for, -1 when it is not clear. loose
// takes less for an answer: it is for what speaks against an offer.
func (t *tally) best(loose bool, twins [][2]int) int {
	best, second := 0, -1
	for i, s := range t.score[1:] {
		switch i++; {
		case s > t.score[best]:
			best, second = i, best
		case second < 0 || s > t.score[second]:
			second = i
		}
	}
	twin := -1
	for _, p := range twins {
		if p == [2]int{best, second} || p == [2]int{second, best} { // the next one is then the third
			twin, second = second, -1
			for i, s := range t.score {
				if i != best && i != twin && (second < 0 || s > t.score[second]) {
					second = i
				}
			}
			if p[0] == twin && t.score[best]-t.score[twin] < 1+0.02*t.words {
				best = twin
			}
		}
	}
	// at least these points, this far before the next one, for this much of the words
	points, lead, share := float32(2), 1+0.02*t.words, float32(0.2)
	if loose {
		points, lead, share = 2, 1, 0.3
	}
	if s := t.score[best]; s < points || s-t.score[second] < lead || s < share*t.words {
		return -1
	}
	return best
}

// twins are pairs that share most of their words: where nothing tells them
// apart, a text is taken for the first. Croatian and Serbian in Latin letters
// are no twins here: neither is the likelier one.
var twins = [][2]string{{"id", "ms"}}

// minWords is the least of a language that is an answer: less is a greeting
// or a name under a mail in another one.
const minWords = 5

// maxText is how much of a text is read, in bytes: more tells nothing new.
const maxText = 16 << 10

// Detect returns the languages that a good part of text is in, as BCP 47
// tags, the main one first; none when it is not sure of the main one.
// Chinese is zh-Hans or zh-Hant, Norwegian is no.
func Detect(text string) []string {
	t := load()
	if len(text) > maxText {
		text = strings.ToValidUTF8(text[:maxText], "")
	}
	text = norm.NFC.String(text)
	c := counter{t: t, sure: map[string]float32{}, maybe: map[string]float32{}}
	for line := range strings.Lines(text) {
		c.line(line)
	}
	return c.answer()
}

// counter adds up a text's lines.
type counter struct {
	t *tables
	// The words in each language: of the lines that are clearly in it, and of
	// those that only look so.
	sure, maybe     map[string]float32
	order           []string // the languages of sure, as they came
	rest            tally    // the lines that say nothing clear
	total           float32  // all words
	han, kana       int
	simple, complex int // characters of one way to write Chinese
}

func (c *counter) found(in map[string]float32, lang string, words float32) {
	if !slices.Contains(c.order, lang) {
		c.order = append(c.order, lang)
	}
	in[lang] += words
}

func (c *counter) line(line string) {
	if codeLine(line) {
		return
	}
	var ta tally
	start := true // of a sentence: a capital there is no name
	for field := range strings.FieldsSeq(line) {
		if address(field) {
			continue
		}
		c.field(field, &start, &ta)
	}
	if ta.words == 0 {
		return
	}
	c.total += ta.words
	if i := ta.best(false, c.t.twins); i >= 0 {
		c.found(c.sure, c.t.tags[i], ta.words)
		return
	}
	if i := ta.best(true, c.t.twins); i >= 0 {
		c.found(c.maybe, c.t.tags[i], ta.words)
	}
	c.rest.add(&ta)
}

// field counts the words of a field, letters between spaces.
func (c *counter) field(field string, start *bool, ta *tally) {
	from := -1
	word := func(to int, elided bool) {
		if from >= 0 {
			w := field[from:to]
			if elided {
				w += "'"
			}
			c.word(w, *start, ta)
			from, *start = -1, false
		}
	}
	for i, r := range field {
		switch {
		case unicode.IsLetter(r) || unicode.Is(unicode.M, r):
			if from < 0 {
				from = i
			}
		case r == '\'' || r == '’':
			word(i, true)
		default:
			word(i, false)
			if strings.ContainsRune(".!?:…•-–—>*", r) {
				*start = true
			}
		}
	}
	word(len(field), false)
}

func (c *counter) word(w string, start bool, ta *tally) {
	r, size := utf8.DecodeRuneInString(w)
	switch {
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana):
		c.cjk(w)
		return
	case unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Arabic, unicode.Devanagari):
	default:
		for _, s := range scripts {
			if unicode.Is(s.table, r) {
				n := float32(1)
				if s.wide {
					n = float32(utf8.RuneCountInString(w)) / 4
				}
				c.total += n
				c.found(c.sure, s.lang, n)
				return
			}
		}
		return
	}
	second, _ := utf8.DecodeRuneInString(w[size:])
	name := !start && unicode.IsUpper(r) && unicode.IsLower(second)
	w = strings.ToLower(w)
	if unicode.Is(unicode.Arabic, r) { // its vowel signs are optional
		w = strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Mn, r) || r == 'ـ' {
				return -1
			}
			return r
		}, w)
	}
	set := c.t.words[w]
	weight := float32(1)
	if set == 0 {
		if name {
			return
		}
		if set = c.t.endings[ending(w)]; set != 0 {
			weight = 0.5
		}
	}
	can := ^uint64(0)
	for _, r := range w {
		if l := c.t.letters[r]; r >= utf8.RuneSelf && l != 0 {
			can &= l
		}
	}
	ta.words++
	for i := range c.t.tags {
		switch bit := uint64(1) << i; {
		case set&bit != 0:
			ta.score[i] += weight
		case can&bit == 0:
			ta.score[i]--
		}
	}
}

// ending is the last three letters of a word of four or more, else "".
func ending(w string) string {
	from := len(w)
	for range 3 {
		_, n := utf8.DecodeLastRuneInString(w[:from])
		from -= n
	}
	if from <= 0 {
		return ""
	}
	return w[from:]
}

// cjk counts a run of Chinese characters and Japanese syllables.
func (c *counter) cjk(w string) {
	for _, r := range w {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			c.kana++
		case unicode.Is(unicode.Han, r):
			c.han++
			if s, ok := c.t.han[r]; ok && s {
				c.simple++
			} else if ok {
				c.complex++
			}
		}
	}
}

// answer is the languages found: the main one needs most of the words, any
// other a good part.
func (c *counter) answer() []string {
	if n := float32(c.han+c.kana) / 2; n > 0 {
		c.total += n
		switch {
		case c.kana*12 >= c.han+c.kana: // Japanese with few kana still has some
			c.found(c.sure, "ja", n)
		case c.simple > 2*c.complex:
			c.found(c.sure, "zh-Hans", n)
		case c.complex > 2*c.simple:
			c.found(c.sure, "zh-Hant", n)
		}
	}
	if i := c.rest.best(false, c.t.twins); i >= 0 {
		c.found(c.sure, c.t.tags[i], c.rest.words)
		delete(c.maybe, c.t.tags[i]) // counted
	}
	main := ""
	for _, l := range c.order {
		if c.sure[l] > c.sure[main] {
			main = l
		}
	}
	if main == "" || c.sure[main] < minWords || c.sure[main] < 0.4*c.total {
		return nil
	}
	out := []string{main}
	for _, l := range c.order {
		if n := c.sure[l] + c.maybe[l]; l != main && n >= 2 && n >= 0.2*c.total {
			out = append(out, l)
		}
	}
	return out
}

// codeLine reports whether a line is program text, a setting or a table of
// signs rather than words.
func codeLine(line string) bool {
	signs, letters := 0, 0
	for _, r := range line {
		switch {
		case strings.ContainsRune("{}[]()<>=;_\\|$#&`~^+*/\"", r):
			signs++
		case unicode.IsLetter(r):
			letters++
		}
	}
	return signs > 2 && signs*8 > letters
}

// address reports whether a field is a link, a mail address, a path or a
// file name: letters that are no words.
func address(field string) bool {
	if strings.ContainsAny(field, "@\\_=") || strings.Contains(field, "://") || strings.HasPrefix(field, "www.") {
		return true
	}
	i := strings.IndexByte(strings.TrimRight(field, ".,;:!?)»\"'"), '.')
	return i > 0 && i+1 < len(field) && field[i+1] < utf8.RuneSelf && unicode.IsLower(rune(field[i+1])) && field[i-1] != '.'
}
