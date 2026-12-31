// Package i18n is AutoCode's own text, in the languages AutoDoc's UI speaks.
package i18n

import "embed"

// Files holds one autocode_<language>.xml for each language, in Qt's TS form.
//
//go:embed *.xml
var Files embed.FS
