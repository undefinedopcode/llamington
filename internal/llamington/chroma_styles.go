package llamington

import (
	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// Custom chroma syntax styles, for themes chroma ships no match for.
//
// Most themes here point ChromaStyle at a style chroma already provides
// (dracula, nord, monokai, ...). These five have none, and a theme's syntax
// colors are the half of it users actually recognize — pointing them at a stock
// style would leave code fences and diff blocks clashing with the surface they
// sit on. chroma's "borland", for instance, is a white-background print style
// with nothing to do with the blue Turbo Pascal IDE.
//
// Each style is built from its own Theme, so the surface, gutter and error
// colors cannot drift from the palette: they are read from the same struct the
// UI derives its lipgloss styles from. Only the genuinely syntax-specific hues
// (keyword, string, ...) are declared separately.
const (
	chromaShadesOfPurple = "shades-of-purple"
	chromaSeoul256       = "seoul256"
	chromaSeoul256Light  = "seoul256-light"
	chromaTurbo          = "turbo"
	chromaGelato         = "gelato-pastello"
)

// syntaxColors are the token roles a palette can't supply, because the UI has
// no equivalent for them. Everything else a chroma style needs (background,
// default text, line-number gutter, error) comes from the Theme.
type syntaxColors struct {
	Comment       string
	CommentItalic bool
	Keyword       string // keywords, storage, operators, tags
	String        string
	Constant      string // numbers, booleans, escapes
	Function      string
	Variable      string // variables, parameters, attributes
	Type          string // classes, types, builtins
}

// registerSyntaxStyle builds a chroma style named t.ChromaStyle from the
// theme's palette plus c, registers it, and returns the name. Registering makes
// chromaStyleName's registry lookup validate it like any built-in — without
// which it would silently fall back to monokai/github.
//
// Called from package-level var initialization. That is safe despite each
// theme's ChromaStyle referencing one of the constants above: the constants
// don't depend on these vars, so there is no initialization cycle.
func registerSyntaxStyle(t Theme, c syntaxColors) string {
	comment := c.Comment
	if c.CommentItalic {
		comment = "italic " + comment
	}

	chromastyles.Register(chroma.MustNewStyle(t.ChromaStyle, chroma.StyleEntries{
		chroma.Background:          t.Fg + " bg:" + t.Bg,
		chroma.Comment:             comment,
		chroma.CommentPreproc:      c.Keyword,
		chroma.Keyword:             c.Keyword,
		chroma.KeywordType:         c.Type,
		chroma.Operator:            c.Keyword,
		chroma.Punctuation:         t.Fg,
		chroma.Name:                c.Variable,
		chroma.NameAttribute:       c.Variable,
		chroma.NameBuiltin:         c.Type,
		chroma.NameClass:           c.Type,
		chroma.NameConstant:        c.Constant,
		chroma.NameDecorator:       c.Function,
		chroma.NameException:       t.Red,
		chroma.NameFunction:        c.Function,
		chroma.NameNamespace:       c.Type,
		chroma.NameTag:             c.Keyword,
		chroma.NameVariable:        c.Variable,
		chroma.LiteralString:       c.String,
		chroma.LiteralStringEscape: c.Constant,
		chroma.LiteralNumber:       c.Constant,
		chroma.GenericDeleted:      t.Red,
		chroma.GenericEmph:         "italic",
		chroma.GenericInserted:     t.Green,
		chroma.GenericStrong:       "bold",
		chroma.GenericSubheading:   c.Type,
		chroma.LineNumbers:         t.Muted,
		chroma.Error:               t.Red,
	}))
	return t.ChromaStyle
}

// Shades of Purple's token colors, straight from the VS Code theme.
var _ = registerSyntaxStyle(shadesOfPurpleTheme(), syntaxColors{
	Comment: "#b362ff", CommentItalic: true,
	Keyword:  "#ff9d00",
	String:   "#a5ff90",
	Constant: "#ff628c",
	Function: "#fad000",
	Variable: "#9effff",
	Type:     "#fb94ff",
})

// seoul256 is a 256-color vim scheme, so its palette is a set of xterm indices
// rather than free hexes; the comments give the index each color resolves from.
var _ = registerSyntaxStyle(seoul256Theme(), syntaxColors{
	Comment:  "#5f875f", // 65
	Keyword:  "#d75f87", // 168
	String:   "#87af87", // 108
	Constant: "#d7875f", // 173
	Function: "#d7af5f", // 179
	Variable: "#87afd7", // 110
	Type:     "#87afaf", // 109
})

var _ = registerSyntaxStyle(seoul256LightTheme(), syntaxColors{
	Comment:  "#5f875f", // 65
	Keyword:  "#af005f", // 125
	String:   "#5f8787", // 66
	Constant: "#af5f00", // 130
	Function: "#875f00", // 94
	Variable: "#005f87", // 24
	Type:     "#875f87", // 96
})

// Turbo mirrors the IDE's own editor highlighting, which only ever used the
// EGA 16: reserved words white, comments gray, strings cyan, numbers green,
// and everything else left as the editor's default yellow.
var _ = registerSyntaxStyle(turboTheme(), syntaxColors{
	Comment:  "#aaaaaa", // light gray
	Keyword:  "bold #ffffff",
	String:   "#55ffff", // light cyan
	Constant: "#55ff55", // light green
	Function: "#ffff55", // yellow
	Variable: "#ffff55", // yellow
	Type:     "#ffffff", // white
})

// Gelato Pastello's token colors, straight from the VS Code theme's scopes.
// The source marks keywords and storage bold italic and comments italic; only
// the comment style survives here, because syntaxColors has no slot for the
// rest and a bold-italic keyword in a terminal code fence is more noise than
// the source theme intends at editor scale.
var _ = registerSyntaxStyle(gelatoTheme(), syntaxColors{
	Comment: "#9d8b81", CommentItalic: true,
	Keyword:  "#d94f70", // keyword, storage.type
	String:   "#e8834a",
	Constant: "#ad6fcf", // constant.numeric, boolean
	Function: "#5370d9", // entity.name.function
	Variable: "#508f8f",
	Type:     "#3fbf99", // entity.name.type
})
