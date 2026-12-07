package bt

import (
	"regexp"
	"strings"
)

// Language packs inside game torrents. Language finds which language a file
// is for, from its name and folders ("fg-selective-french.bin",
// "Languages/German/speech.pak", "sound_fr-FR.pak"); "" = not a language
// pack (most files).

var langNames = []struct{ name, words string }{
	{"english", "english|eng|en-us|en-gb|enus|engb"},
	{"french", "french|francais|français|fr-fr|frfr"},
	{"german", "german|deutsch|de-de|dede"},
	{"spanish", "spanish|espanol|español|es-es|eses|es-mx|esmx|latam|latin-american|latinoamericano|mexican"},
	{"italian", "italian|italiano|it-it|itit"},
	{"portuguese", "portuguese|portugues|português|brazilian|brazil|pt-br|ptbr|pt-pt|ptpt"},
	{"russian", "russian|russkiy|ru-ru|ruru"},
	{"polish", "polish|polski|pl-pl|plpl"},
	{"czech", "czech|cesky|čeština|cs-cz|cscz"},
	{"hungarian", "hungarian|magyar|hu-hu|huhu"},
	{"turkish", "turkish|turkce|türkçe|tr-tr|trtr"},
	{"ukrainian", "ukrainian|uk-ua|ukua"},
	{"dutch", "dutch|nederlands|nl-nl|nlnl"},
	{"swedish", "swedish|svenska|sv-se|svse"},
	{"norwegian", "norwegian|norsk|no-no|nb-no"},
	{"danish", "danish|dansk|da-dk|dadk"},
	{"finnish", "finnish|suomi|fi-fi|fifi"},
	{"greek", "greek|el-gr|elgr"},
	{"romanian", "romanian|ro-ro|roro"},
	{"arabic", "arabic|ar-sa|arsa|ar-ae"},
	{"hebrew", "hebrew|he-il"},
	{"thai", "thai|th-th|thth"},
	{"vietnamese", "vietnamese|vi-vn"},
	{"indonesian", "indonesian|id-id"},
	{"japanese", "japanese|ja-jp|jajp|jp-jp"},
	{"korean", "korean|ko-kr|kokr"},
	{"chinese", "chinese|zh-cn|zhcn|zh-tw|zhtw|zh-hk|schinese|tchinese|mandarin|cantonese"},
}

// Two-letter codes, only where they stand as a word of their own next to a
// language-ish word or folder ("speech_fr.pak", "lang/de/", "audio-es").
var langCodes = map[string]string{
	"en": "english", "fr": "french", "de": "german", "es": "spanish", "it": "italian", "pt": "portuguese",
	"br": "portuguese", "ru": "russian", "pl": "polish", "cs": "czech", "cz": "czech", "hu": "hungarian",
	"tr": "turkish", "nl": "dutch", "sv": "swedish", "ja": "japanese", "jp": "japanese", "ko": "korean",
	"kr": "korean", "zh": "chinese", "cn": "chinese", "tw": "chinese", "ar": "arabic", "uk": "ukrainian",
}

var (
	langRes  []*regexp.Regexp
	codeHint = regexp.MustCompile(`(?i)(^|[^a-z])(lang|language|languages|locale|locales|loc|localization|localisation|speech|voice|voices|vo|audio|sound|sounds|text|texts|subtitles|subs|dub|dubbing)([^a-z]|$)`)
	codeWord = regexp.MustCompile(`(?i)(^|[^a-z0-9])([a-z]{2})([^a-z0-9]|$)`)
)

func init() {
	for _, l := range langNames {
		langRes = append(langRes, regexp.MustCompile(`(?i)(^|[^a-z])(`+l.words+`)([^a-z]|$)`))
	}
}

// Language is the language a file of a torrent is for ("" = none).
func Language(path string) string {
	p := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	found := ""
	at := -1
	// The last mention wins ("English/Data/french.pak" is French).
	for i, re := range langRes {
		for _, m := range re.FindAllStringSubmatchIndex(p, -1) {
			if m[4] > at {
				at, found = m[4], langNames[i].name
			}
		}
	}
	if found != "" {
		return found
	}
	if !codeHint.MatchString(p) {
		return ""
	}
	// "speech_fr.pak", "lang/de/menu.txt": a two-letter code as a word.
	for _, m := range codeWord.FindAllStringSubmatchIndex(p, -1) {
		if l, ok := langCodes[p[m[4]:m[5]]]; ok && m[4] > at {
			at, found = m[4], l
		}
	}
	return found
}
