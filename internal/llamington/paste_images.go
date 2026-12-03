package llamington

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Pasting a picture on a machine other than the one llamington runs on
// can't go through the system clipboard: xclip reads the server's. Rex
// solves it in the client: pasting a copied image or screenshot into a
// terminal on another host uploads the file there and types its path, as a
// paste. Terminals do the same when files are dropped on them. So a paste
// that is nothing but paths to image files is taken as those images, the
// way Ctrl+V takes one from the clipboard.

// Limits on what a paste may attach.
const (
	maxPastedImages    = 10
	maxPastedImageSize = 20 << 20 // bytes per file
)

// pastedImagePaths returns the files a paste names when every word of it is
// a path to an existing image file, or nil when it is anything else (prose,
// code, a path to a non-image), which is then pasted as text. Relative paths
// resolve against cwd.
func pastedImagePaths(text, cwd string) []string {
	words, ok := splitPastedWords(text)
	if !ok || len(words) == 0 || len(words) > maxPastedImages {
		return nil
	}
	paths := make([]string, 0, len(words))
	for _, w := range words {
		p := pastedPath(w, cwd)
		if p == "" || !isImageFile(p) {
			return nil
		}
		paths = append(paths, p)
	}
	return paths
}

// pastedPath turns one pasted word into a file path: a file:// URL is
// decoded, ~ is the home directory, and a relative path is under cwd.
func pastedPath(w, cwd string) string {
	if strings.HasPrefix(w, "file://") {
		u, err := url.Parse(w)
		if err != nil || (u.Host != "" && u.Host != "localhost") {
			return ""
		}
		w = u.Path
	}
	if w == "~" || strings.HasPrefix(w, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		w = filepath.Join(home, strings.TrimPrefix(w, "~"))
	}
	if !filepath.IsAbs(w) {
		if cwd == "" {
			return ""
		}
		w = filepath.Join(cwd, w)
	}
	return filepath.Clean(w)
}

// isImageFile reports whether p is a regular file, not too large, whose
// contents start like PNG, JPEG, GIF or WebP.
func isImageFile(p string) bool {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxPastedImageSize {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := f.Read(head)
	return detectMIMEType(head[:n]) != ""
}

// splitPastedWords splits a paste into words the way a shell would, which is
// how terminals and Rex quote the paths they type: whitespace separates
// words, '...' is literal, "..." honours \" \\ \$ and \`, and a backslash
// outside quotes escapes the next character (as in "my\ file.png"). ok is
// false for an unbalanced quote.
func splitPastedWords(text string) (words []string, ok bool) {
	var cur strings.Builder
	inWord := false
	runes := []rune(strings.TrimSpace(text))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\'':
			inWord = true
			j := i + 1
			for j < len(runes) && runes[j] != '\'' {
				cur.WriteRune(runes[j])
				j++
			}
			if j >= len(runes) {
				return nil, false
			}
			i = j
		case r == '"':
			inWord = true
			j := i + 1
			for ; j < len(runes) && runes[j] != '"'; j++ {
				if runes[j] == '\\' && j+1 < len(runes) && strings.ContainsRune("\"\\$`", runes[j+1]) {
					j++
				}
				cur.WriteRune(runes[j])
			}
			if j >= len(runes) {
				return nil, false
			}
			i = j
		case r == '\\':
			inWord = true
			if i+1 < len(runes) {
				i++
				cur.WriteRune(runes[i])
			}
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			inWord = true
			cur.WriteRune(r)
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, true
}

// attachPastedImages queues the images a paste names and shows each in the
// transcript. It reports whether the paste was taken as images; when not,
// the caller pastes it as text.
func (m *Model) attachPastedImages(text string) bool {
	paths := pastedImagePaths(text, m.cwd)
	if len(paths) == 0 {
		return false
	}
	var imgs []PendingImage
	for _, p := range paths {
		img, err := loadImageFromFile(p)
		if err != nil {
			return false
		}
		imgs = append(imgs, *img)
	}
	for _, img := range imgs {
		m.pendingImages = append(m.pendingImages, img)
		m.messages = append(m.messages, m.imageMessage(img, "Image pasted"))
	}
	m.setChatContent(m.renderChat())
	m.viewport.GotoBottom()
	return true
}
