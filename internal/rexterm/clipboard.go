package rexterm

import "encoding/base64"

// ClipboardSequence encodes text as an OSC 52 clipboard write. The terminal
// puts it on the clipboard of the machine the user is looking at, which in
// Rex is the Mac or phone running the app, not the server llamington runs
// on.
func ClipboardSequence(text string) string {
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\"
}
