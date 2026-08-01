package llamington

import (
	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// chromaShadesOfPurple is the registry name of the syntax style built below.
// Every other theme points ChromaStyle at a style chroma already ships; Shades
// of Purple has none, and its syntax colors are the most recognizable half of
// the theme, so pointing at a stock style (monokai's greens and pinks, or
// witchhazel's mauve) would leave code fences and diffs clashing with the
// surface they sit on.
const chromaShadesOfPurple = "shades-of-purple"

// Token colors from the VS Code theme. Named here rather than inlined so the
// mapping below reads as roles, and so styles.go's palette can be checked
// against the same values (TestShadesOfPurpleChromaMatchesPalette).
const (
	sopBackground = "#2d2b55"
	sopForeground = "#ffffff"
	sopComment    = "#b362ff" // italic purple
	sopKeyword    = "#ff9d00" // keywords, storage, operators, tags
	sopString     = "#a5ff90"
	sopConstant   = "#ff628c" // numbers, booleans, language constants
	sopFunction   = "#fad000" // functions and the theme's signature gold
	sopVariable   = "#9effff" // variables, parameters, attributes
	sopType       = "#fb94ff" // classes, types, support identifiers
	sopInvalid    = "#ec3a37"
	sopGutter     = "#a599e9" // line numbers
)

// register the style at package init so chromaStyleName's registry lookup
// validates it like any built-in. Register returns the style; the blank
// assignment keeps it a package-level side effect without an init func.
var _ = chromastyles.Register(chroma.MustNewStyle(chromaShadesOfPurple, chroma.StyleEntries{
	chroma.Background:          sopForeground + " bg:" + sopBackground,
	chroma.Comment:             "italic " + sopComment,
	chroma.CommentPreproc:      sopKeyword,
	chroma.Keyword:             sopKeyword,
	chroma.KeywordType:         sopType,
	chroma.Operator:            sopKeyword,
	chroma.Punctuation:         sopForeground,
	chroma.Name:                sopVariable,
	chroma.NameAttribute:       sopVariable,
	chroma.NameBuiltin:         sopType,
	chroma.NameClass:           sopType,
	chroma.NameConstant:        sopConstant,
	chroma.NameDecorator:       sopFunction,
	chroma.NameException:       sopInvalid,
	chroma.NameFunction:        sopFunction,
	chroma.NameNamespace:       sopType,
	chroma.NameTag:             sopKeyword,
	chroma.NameVariable:        sopVariable,
	chroma.LiteralString:       sopString,
	chroma.LiteralStringEscape: sopConstant,
	chroma.LiteralNumber:       sopConstant,
	chroma.GenericDeleted:      sopInvalid,
	chroma.GenericEmph:         "italic",
	chroma.GenericInserted:     sopString,
	chroma.GenericStrong:       "bold",
	chroma.GenericSubheading:   sopType,
	chroma.LineNumbers:         sopGutter,
	chroma.Error:               sopInvalid,
}))
