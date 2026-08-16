package rag

import (
	"strconv"
	"strings"
)

// dupOverlapThreshold is the significant-token overlap coefficient
// (|A∩B| / min(|A|,|B|)) at or above which two fragments are treated as
// near-duplicates and only the higher-ranked one is injected. Catches the same
// guidance appearing in multiple sources (e.g. builtin defaults restated in a
// project doc) without penalizing fragments that merely share vocabulary.
const dupOverlapThreshold = 0.8

// minOverlapTrimChars is the shortest shared prefix/suffix treated as chunk
// overlap when trimming adjacent chunks. addOverlap carries up to chunkOverlap
// characters forward (shortened only to the next word boundary), so genuine
// overlaps are far longer than this; the floor guards against trimming a
// coincidental short match.
const minOverlapTrimChars = 40

// dropInjected filters out fragments already returned by a previous Query on
// this manager: they are baked into the conversation history, so re-injecting
// them only repeats tokens the model already has. Runs before topK/cutoff so
// fresh candidates backfill the freed slots.
func (m *Manager) dropInjected(ranked []rankedFragment) []rankedFragment {
	m.injectedMu.Lock()
	defer m.injectedMu.Unlock()
	if len(m.injected) == 0 {
		return ranked
	}
	out := ranked[:0:0]
	for _, rf := range ranked {
		if _, seen := m.injected[rf.result.ID]; !seen {
			out = append(out, rf)
		}
	}
	return out
}

// markInjected records the fragments a Query call actually returned.
func (m *Manager) markInjected(survivors []rankedFragment) {
	m.injectedMu.Lock()
	defer m.injectedMu.Unlock()
	if m.injected == nil {
		m.injected = make(map[string]struct{}, len(survivors))
	}
	for _, rf := range survivors {
		m.injected[rf.result.ID] = struct{}{}
	}
}

// resetInjected clears the injected-fragment record (used by Reload: content
// may have changed, so previously injected IDs no longer describe what the
// model saw).
func (m *Manager) resetInjected() {
	m.injectedMu.Lock()
	m.injected = nil
	m.injectedMu.Unlock()
}

// dropNearDuplicates keeps ranked fragments in order, dropping any whose
// content is a near-duplicate of an already-kept fragment.
func dropNearDuplicates(ranked []rankedFragment) []rankedFragment {
	if len(ranked) < 2 {
		return ranked
	}
	kept := ranked[:0:0]
	var keptSets []map[string]struct{}
	for _, rf := range ranked {
		set := queryTerms(rf.result.Content)
		dup := false
		for j := range kept {
			if nearDuplicate(rf.result.Content, kept[j].result.Content, set, keptSets[j]) {
				dup = true
				break
			}
		}
		if !dup {
			kept = append(kept, rf)
			keptSets = append(keptSets, set)
		}
	}
	return kept
}

// nearDuplicate reports whether two fragment contents say substantially the
// same thing: one literally contains the other, or their significant-token
// overlap coefficient meets dupOverlapThreshold.
func nearDuplicate(a, b string, sa, sb map[string]struct{}) bool {
	if strings.Contains(a, b) || strings.Contains(b, a) {
		return true
	}
	small, big := sa, sb
	if len(sb) < len(sa) {
		small, big = sb, sa
	}
	if len(small) == 0 {
		return false
	}
	inter := 0
	for w := range small {
		if _, ok := big[w]; ok {
			inter++
		}
	}
	return float32(inter) >= dupOverlapThreshold*float32(len(small))
}

// chunkID splits a chunked fragment ID ("<base>-chunk<N>") into its base and
// chunk index. ok is false for non-chunk IDs.
func chunkID(id string) (base string, n int, ok bool) {
	i := strings.LastIndex(id, "-chunk")
	if i < 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[i+len("-chunk"):])
	if err != nil || n < 0 {
		return "", 0, false
	}
	return id[:i], n, true
}

// renderContents returns the content to inject for each survivor. When two
// consecutive chunks of the same source fragment are both selected, the later
// chunk's overlap prefix (the tail of the previous chunk that addOverlap
// carried forward) is stripped so the shared text appears only once in the
// context block.
func renderContents(survivors []rankedFragment) []string {
	type chunkKey struct {
		base string
		n    int
	}
	byChunk := make(map[chunkKey]int)
	for i, rf := range survivors {
		if base, n, ok := chunkID(rf.result.ID); ok {
			byChunk[chunkKey{base, n}] = i
		}
	}
	out := make([]string, len(survivors))
	for i, rf := range survivors {
		content := rf.result.Content
		if base, n, ok := chunkID(rf.result.ID); ok && n > 0 {
			if pi, found := byChunk[chunkKey{base, n - 1}]; found {
				content = trimOverlapPrefix(content, survivors[pi].result.Content, rf.result.Metadata["section"])
			}
		}
		out[i] = content
	}
	return out
}

// trimOverlapPrefix strips from content the longest prefix of its body (after
// the embedded "## <section>" heading) that is also a suffix of prev — the
// overlap region duplicated between adjacent chunks. Returns content unchanged
// when no sufficiently long overlap is found or trimming would empty the body.
func trimOverlapPrefix(content, prev, section string) string {
	body := stripHeading(section, content)
	max := chunkOverlap
	if max > len(body) {
		max = len(body)
	}
	for k := max; k >= minOverlapTrimChars; k-- {
		if !strings.HasSuffix(prev, body[:k]) {
			continue
		}
		trimmed := strings.TrimLeft(body[k:], "\n")
		if trimmed == "" {
			return content
		}
		return embedText(section, trimmed)
	}
	return content
}
