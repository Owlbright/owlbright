package main

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
)

// phoneT translates one text for the phone.
func phoneT(lang, s string) string {
	if t := phoneText[lang][s]; t != "" {
		return t
	}
	return s
}

var phoneHolderRe = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

// mobilePage is the phone page in one language: the html lang, the
// translations the page's L() reads, and the {{text}} holders in the HTML.
func mobilePage(lang string) string {
	if phoneText[lang] == nil {
		lang = "en"
	}
	dict, _ := json.Marshal(phoneText[lang])
	if lang == "en" {
		dict = []byte("{}")
	}
	page := strings.Replace(mobileHTML, "{{LANG}}", lang, 1)
	page = strings.Replace(page, "{{DICT}}", strings.ReplaceAll(string(dict), "</", `<\/`), 1)
	return phoneHolderRe.ReplaceAllStringFunc(page, func(m string) string {
		return html.EscapeString(phoneT(lang, m[2:len(m)-2]))
	})
}
