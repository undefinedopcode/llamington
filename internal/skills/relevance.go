package skills

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Matcher picks the skills a prompt looks relevant to, by the words they
// share, with no embedding model: it has to work on every setup, including
// ones without one. A prompt word that matches a skill's name or keywords
// counts for more than one matching its description, and a word found in
// many skills' descriptions counts for less than a distinctive one.
type Matcher struct {
	skills []skillTerms
	df     map[string]int // how many skills' descriptions use each term
}

type skillTerms struct {
	skill  Skill
	strong map[string]bool // name and keyword terms
	weak   map[string]bool // description terms
}

// Weights and the bar a skill must clear to be hinted.
const (
	strongWeight = 3.0
	weakWeight   = 1.0
	minScore     = 3.0
)

// NewMatcher indexes skills for Match.
func NewMatcher(list []Skill) *Matcher {
	m := &Matcher{df: map[string]int{}}
	for _, s := range list {
		st := skillTerms{skill: s, strong: map[string]bool{}, weak: map[string]bool{}}
		for _, t := range terms(s.Name) {
			st.strong[t] = true
		}
		for _, k := range s.Keywords {
			for _, t := range terms(k) {
				st.strong[t] = true
			}
		}
		for _, t := range terms(s.Description) {
			st.weak[t] = true
		}
		for t := range st.weak {
			m.df[t]++
		}
		m.skills = append(m.skills, st)
	}
	return m
}

// Match returns up to max skills relevant to prompt, best first, leaving out
// those skip names (already loaded ones).
func (m *Matcher) Match(prompt string, max int, skip func(name string) bool) []Skill {
	if m == nil || len(m.skills) == 0 || max <= 0 {
		return nil
	}
	pt := map[string]bool{}
	for _, t := range terms(prompt) {
		pt[t] = true
	}
	if len(pt) == 0 {
		return nil
	}
	n := float64(len(m.skills))
	type scored struct {
		s     Skill
		score float64
	}
	var hits []scored
	for _, st := range m.skills {
		if skip != nil && skip(st.skill.Name) {
			continue
		}
		score := 0.0
		for t := range pt {
			switch {
			case st.strong[t]:
				score += strongWeight
			case st.weak[t]:
				// Rarer words say more: a word in every description is
				// worth little, one in a single description its full weight.
				idf := math.Log(1 + n/float64(m.df[t]))
				score += weakWeight * idf / math.Log(1+n)
			}
		}
		if score >= minScore {
			hits = append(hits, scored{st.skill, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	var out []Skill
	for i := 0; i < len(hits) && i < max; i++ {
		out = append(out, hits[i].s)
	}
	return out
}

// terms splits text into lower-case, lightly stemmed words of three letters
// or more, without common English filler words.
func terms(text string) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := words[:0]
	for _, w := range words {
		if len(w) < 3 || stopWords[w] {
			continue
		}
		out = append(out, stem(w))
	}
	return out
}

// stem strips a few English suffixes so "tests", "testing" and "tested"
// meet "test". Crude on purpose: it only has to make the same word match
// itself in another form.
func stem(w string) string {
	for _, suf := range []string{"ing", "ies", "ed", "es", "s"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
			w = strings.TrimSuffix(w, suf)
			if suf == "ies" {
				w += "y"
			}
			break
		}
	}
	return w
}

var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the and for are but not you your yours with this that these those
		from have has had was were will would could should can may might must shall into onto over under
		about above after again all any been before being below between both did does doing done down during
		each few further here how its itself just more most now off once only other our out own same she
		some such than then there they them their what when where which while who whom why also use used
		using want wants like make made get got let lets please thanks thank need needs one two very well
		able else ever every okay yes via etc it's i'm don't can't won't`) {
		m[w] = true
	}
	return m
}()
