package bt

import "testing"

func TestLanguage(t *testing.T) {
	for path, want := range map[string]string{
		"Tea Quest/fg-selective-english.bin":                    "english",
		"fg-selective-french.bin":                               "french",
		"fg-selective-russian.bin":                              "russian",
		"Languages/German/speech.pak":                           "german",
		"Languages/Spanish/speech.pak":                          "spanish",
		"Data/sound_fr-FR.pak":                                  "french",
		"Data/Localization/zh-CN/text.bin":                      "chinese",
		"speech_de.pak":                                         "german",
		"lang/pt/menu.txt":                                      "portuguese",
		"audio/it/voices.pck":                                   "italian",
		"English/Data/french.pak":                               "french",
		"setup.exe":                                             "",
		"Data/game.bin":                                         "",
		"MD5/checksum.md5":                                      "",
		"_Redist/vcredist_x64.exe":                              "",
		"Data/textures_de.pak":                                  "", // "de" without a language-ish word: not sure, so not a language pack
		"Movies/intro_uk.bik":                                   "",
		"Videos/Germany travel.mp4":                             "",
		"Readme - Brazilian Portuguese translation.txt":         "portuguese",
		"Game/Content/Paks/pakchunk1-WindowsNoEditor_ja-JP.pak": "japanese",
	} {
		if got := Language(path); got != want {
			t.Errorf("Language(%q) = %q, want %q", path, got, want)
		}
	}
}
