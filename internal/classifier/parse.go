package classifier

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"magnetharvester/internal/model"
)

var (
	tagRE           = regexp.MustCompile(`^\[([^\[\]]{1,80})\]\s*`)
	groupRE         = regexp.MustCompile(`(?:-\s*|\[)([\pL\d][\pL\d@]{1,31})\]?\s*$`)
	crcRE           = regexp.MustCompile(`(?i)^[a-f\d]{8}$`)
	shortLanguageRE = regexp.MustCompile(`(?i)\b(?:zh|en|ja|ko|de|fr|es|it|pt|ru|hi|ar|pl|nl|tr)(?:-(?:cn|tw|hk|us|gb|jp|kr|br))?\b`)
	yearRE          = regexp.MustCompile(`\b(?:18|19|20)\d{2}\b|(?:18|19|20)\d{2}年`)
	dateRE          = regexp.MustCompile(`\b(?:19|20)\d{2}[ -](?:0[1-9]|1[0-2])[ -](?:0[1-9]|[12]\d|3[01])\b`)
	seasonRE        = regexp.MustCompile(`(?i)\bs(?:eason)?[ -]?(\d{1,3})(?:[ -]*e(?:p(?:isode)?)?[ -]?(\d{1,4}))?(?:e\d+)*\b|\b(\d{1,2})x(\d{1,3})\b|\b(?:ep(?:isode)?|e)[ -]?(\d{1,4})\b`)
	cnEpisodeRE     = regexp.MustCompile(`第\s*([零〇一二三四五六七八九十两\d]{1,4})\s*([季集话話])`)
	animeEpisodeRE  = regexp.MustCompile(`(?i)(?:\s+-\s*|\[)(\d{1,3})(?:v\d+)?(?:\]|\b)`)
	resolutionRE    = regexp.MustCompile(`(?i)\b(?:(?:[1-9]\d{2,3}x)?(4320|2160|1440|1080|720|576|540|480|360)([pi])?|([248])k|uhd|fhd)\b`)
	codecRE         = regexp.MustCompile(`(?i)\b(?:[hx][ -]?26[45]|avc|hevc|av1|vp[89]|xvid|divx|mpeg[ -]?[24])\b`)
	sourceRE        = regexp.MustCompile(`(?i)\b(?:web[ -]?(?:dl[ -]?)?rip|web[ -]?dl|web|blu[ -]?ray|bd(?:[ -]?remux|rip|25|50)?|br[ -]?rip|uhd[ -]?bd|hdtv|dvd[ -]?(?:rip|scr|[59])?|hdcam|hd[ -]?ts|camrip|remux)\b`)
	extraRE         = regexp.MustCompile(`(?i)\b(?:hdr10?|hdr10plus|dolby vision|10[ -]?bit|dts|ddp|truehd|atmos|aac|eac3|ac3|remastered|extended|director'?s cut|bluray|proper|repack|multi|dual audio|complete|amzn|nf|dsnp|atvp|hmax)\b`)
	imdbRE          = regexp.MustCompile(`(?i)\b(?:imdb[ =:#-]*)?(tt\d{7,10})\b`)
	tmdbRE          = regexp.MustCompile(`(?i)\btmdb(?:id)?[ =:#-]+(\d{1,9})\b`)
	langRE          = regexp.MustCompile(`(?i)\b(?:english|eng|chinese|mandarin|cantonese|chs|cht|chi|zho|japanese|jap|jpn|korean|kor|german|deu|ger|french|fra|fre|vostfr|truefrench|spanish|spanish latino|spa|espanol|italian|ita|russian|rus|portuguese|por|hindi|hin|tamil|telugu|turkish|tur|arabic|ara|thai|polish|pol|dutch|nld|indonesian|vietnamese|ukrainian|ukr)\b|简体|繁体|简中|繁中|簡中|繁中|简繁|簡繁|中字|国语|國語|中文|粤语|粵語|中英|英语|英語|日语|日語|日文|韩语|韓語`)
)

var languages = map[string]string{
	"english": "en", "eng": "en", "英语": "en", "英語": "en",
	"chinese": "zh", "mandarin": "zh", "cantonese": "zh", "chs": "zh", "cht": "zh", "chi": "zh", "zho": "zh",
	"japanese": "ja", "jap": "ja", "jpn": "ja", "日语": "ja", "日語": "ja", "日文": "ja",
	"korean": "ko", "kor": "ko", "韩语": "ko", "韓語": "ko",
	"german": "de", "deu": "de", "ger": "de", "french": "fr", "fra": "fr", "fre": "fr", "vostfr": "fr", "truefrench": "fr",
	"spanish": "es", "spanish latino": "es", "spa": "es", "espanol": "es", "italian": "it", "ita": "it", "russian": "ru", "rus": "ru",
	"portuguese": "pt", "por": "pt", "hindi": "hi", "hin": "hi", "tamil": "ta", "telugu": "te", "turkish": "tr", "tur": "tr",
	"arabic": "ar", "ara": "ar", "thai": "th", "polish": "pl", "pol": "pl", "dutch": "nl", "nld": "nl", "indonesian": "id",
	"vietnamese": "vi", "ukrainian": "uk", "ukr": "uk",
}

var (
	cnDigits     = strings.NewReplacer("〇", "零", "两", "二")
	noSeparators = strings.NewReplacer(" ", "", "-", "")
)

func number(s string) int { v, _ := strconv.Atoi(s); return v }

func cnNumber(s string) int {
	if v := number(s); v != 0 {
		return v
	}
	const digits = "零一二三四五六七八九"
	s = cnDigits.Replace(s)
	v, tens := 0, 0
	for _, c := range s {
		if c == '十' {
			tens = max(1, v) * 10
			v = 0
			continue
		}
		if i := strings.IndexRune(digits, c); i >= 0 {
			v = v*10 + i/3
		}
	}
	return tens + v
}

func compact(token string) string {
	return strings.ToLower(noSeparators.Replace(token))
}

func isAttribute(g string) bool {
	for _, re := range []*regexp.Regexp{crcRE, langRE, resolutionRE, codecRE, yearRE, seasonRE, sourceRE, imdbRE, tmdbRE, extraRE} {
		if re.MatchString(g) {
			return true
		}
	}
	return strings.EqualFold(g, "dl") || strings.EqualFold(g, "rip") || number(g) != 0
}

func parseName(raw string) (model.Media, bool, bool) {
	var m model.Media
	ext := strings.ToLower(path.Ext(raw))
	if formats[ext] != "" || ext == ".torrent" || ext == ".rar" || ext == ".zip" || ext == ".7z" {
		raw = raw[:len(raw)-len(ext)]
	}
	s := strings.TrimSpace(clean(raw))
	anime := animeRE.MatchString(s)
	series := false
	end := len(s)
	// Leading bracketed tags commonly identify a release group or tracker.
	// Leave a single bracketed title intact when it is the entire name.
	start := 0
	for {
		a := tagRE.FindStringSubmatch(s[start:])
		if a == nil || len(a[0])+start == len(s) {
			break
		}
		if !isAttribute(a[1]) {
			if m.ReleaseGroup != "" {
				break
			}
			if next := tagRE.FindStringSubmatch(s[start+len(a[0]):]); next != nil && isAttribute(next[1]) && !animeRE.MatchString(a[1]) {
				break
			}
			m.ReleaseGroup = a[1]
		}
		start += len(a[0])
	}
	cut := func(i int) {
		if i > start && i < end && strings.Trim(s[start:i], " []()-{}/") != "" {
			end = i
		}
	}
	token := func(re *regexp.Regexp) []string {
		p := re.FindStringSubmatchIndex(s)
		if p == nil {
			return nil
		}
		cut(p[0])
		out := make([]string, len(p)/2)
		for i := 0; i < len(p); i += 2 {
			if p[i] >= 0 {
				out[i/2] = s[p[i]:p[i+1]]
			}
		}
		return out
	}
	if a := token(imdbRE); a != nil {
		m.IMDBID = strings.ToLower(a[1])
	}
	if a := token(tmdbRE); a != nil {
		m.TMDBID = number(a[1])
	}
	if a := token(seasonRE); a != nil {
		series = true
		m.Season = number(a[1] + a[3])
		m.Episode = number(a[2] + a[4] + a[5])
	}
	for _, p := range cnEpisodeRE.FindAllStringSubmatchIndex(s, 2) {
		cut(p[0])
		series = true
		n := cnNumber(s[p[2]:p[3]])
		if s[p[4]:p[5]] == "季" {
			m.Season = n
		} else {
			m.Episode = n
		}
	}
	if a := token(resolutionRE); a != nil {
		switch strings.ToLower(a[0]) {
		case "8k":
			m.Resolution = "4320p"
		case "uhd", "4k":
			m.Resolution = "2160p"
		case "2k", "fhd":
			m.Resolution = "1080p"
		default:
			m.Resolution = a[1] + "p"
			if strings.EqualFold(a[2], "i") {
				m.Resolution = a[1] + "i"
			}
		}
	}
	if a := token(codecRE); a != nil {
		switch compact(a[0]) {
		case "h264", "x264", "avc":
			m.Codec = "H.264"
		case "h265", "x265", "hevc":
			m.Codec = "H.265"
		default:
			m.Codec = strings.ToUpper(compact(a[0]))
		}
	}
	if a := token(sourceRE); a != nil {
		switch compact(a[0]) {
		case "webdl":
			m.VideoSource = "WEB-DL"
		case "webrip", "webdlrip":
			m.VideoSource = "WEBRip"
		case "bluray", "bd", "bd25", "bd50", "uhdbd", "bdremux":
			m.VideoSource = "BluRay"
		case "bdrip":
			m.VideoSource = "BDRip"
		case "brrip":
			m.VideoSource = "BRRip"
		case "dvdrip":
			m.VideoSource = "DVDRip"
		default:
			m.VideoSource = strings.ToUpper(compact(a[0]))
		}
	}
	if !series && (anime || start > 0 && m.Resolution != "") {
		if a := token(animeEpisodeRE); a != nil {
			series = true
			anime = true
			m.Episode = number(a[1])
		}
	}
	if dateRE.MatchString(s) {
		series = true
	}
	for _, p := range yearRE.FindAllStringIndex(s, -1) {
		// A leading number may be the entire title (e.g. "1917.2019").
		if p[0] <= start || strings.Trim(s[start:p[0]], " []()-{}/") == "" {
			continue
		}
		cut(p[0])
		m.Year = number(s[p[0] : p[0]+4])
		break
	}
	for _, p := range langRE.FindAllStringIndex(s, -1) {
		label := strings.ToLower(s[p[0]:p[1]])
		if label == "中英" {
			m.Languages = append(m.Languages, "en")
		}
		lang := languages[label]
		if lang == "" {
			lang = "zh"
		}
		m.Languages = append(m.Languages, lang)
		// A language in a multi-word title need not be a language tag.
		if p[0] > 0 && strings.ContainsAny(s[p[0]-1:p[0]], "[(") || p[1] == len(s) || utf8.RuneCountInString(label) <= 3 {
			cut(p[0])
		}
	}
	for _, p := range shortLanguageRE.FindAllStringIndex(s, -1) {
		// Short language codes frequently overlap ordinary words ("It").
		if p[0] < end && (p[0] == 0 || s[p[0]-1] != '[' && s[p[0]-1] != '(') {
			continue
		}
		cut(p[0])
		m.Languages = append(m.Languages, strings.ToLower(s[p[0]:p[0]+2]))
	}
	slices.Sort(m.Languages)
	m.Languages = slices.Compact(m.Languages)
	if series || m.Resolution != "" || m.Codec != "" || m.VideoSource != "" || m.Year != 0 {
		token(extraRE)
	}
	if p := groupRE.FindStringSubmatchIndex(s); p != nil && p[0] >= end {
		g := s[p[2]:p[3]]
		if !isAttribute(g) && !shortLanguageRE.MatchString(g) {
			m.ReleaseGroup = g
		}
	}
	m.Title = strings.Join(strings.Fields(strings.Trim(s[start:end], " [](){}-:/|")), " ")
	if m.Title == "" {
		m.Title = strings.TrimSpace(raw)
	}
	return m, series, anime
}
