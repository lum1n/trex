// Package hints finds things worth copying or opening in a line of
// terminal text (URLs, paths, git SHAs, addresses) and makes the short
// labels hint mode types to pick one, as kitty's hints and tmux-thumbs do.
package hints

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Kind is what a match is.
type Kind int

const (
	URL  Kind = iota // a URL with a scheme
	Port             // localhost:PORT and the like
	IP               // an IPv4 address, maybe with a port
	Path             // a file path, maybe with :line[:col]
	SHA              // a git commit hash
)

func (k Kind) String() string {
	return [...]string{"url", "port", "ip", "path", "sha"}[k]
}

// Match is one thing found in a line.
type Match struct {
	Kind       Kind
	Text       string // what was matched, as it appears
	Start, End int    // rune offsets in the line, End exclusive
	Path       string // for Path: the path without :line[:col]
	Line       int    // for Path: the line number, or 0
	Port       int    // for Port: the port
}

// OpenURL is the URL to open for a match, or "" if it isn't something a
// browser opens.
func (m Match) OpenURL() string {
	switch m.Kind {
	case URL:
		return m.Text
	case Port:
		return "http://localhost:" + strconv.Itoa(m.Port)
	case IP:
		return "http://" + m.Text
	}
	return ""
}

var (
	urlRe  = regexp.MustCompile(`\b(?:https?|ftp|file|ssh|git|wss?)://[^\s<>"'` + "`" + `{}|\\^]+`)
	portRe = regexp.MustCompile(`(?:\blocalhost|\b127\.0\.0\.1|\b0\.0\.0\.0|\[::1?\]):(\d{1,5})\b`)
	ipRe   = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?::(\d{1,5}))?\b`)
	pathRe = regexp.MustCompile(`(?:(?:~|\.\.?)?/)?[\w.+@%~-]+(?:/[\w.+@%~-]+)*/?(?::(\d+)(?::(\d+))?)?`)
	shaRe  = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	extRe  = regexp.MustCompile(`^[^.]+.*\.[A-Za-z][A-Za-z0-9]{0,7}$`)
)

// Find returns the matches in line, in order, without overlaps. Where
// matches overlap the more specific kind wins: a URL over the path inside
// it, a path over a hash that is one of its parts.
func Find(line string) []Match {
	var all []Match
	add := func(m Match, ok bool) {
		if ok && m.Text != "" {
			all = append(all, m)
		}
	}
	for _, loc := range urlRe.FindAllStringIndex(line, -1) {
		add(urlMatch(line, loc))
	}
	for _, loc := range portRe.FindAllStringSubmatchIndex(line, -1) {
		add(portMatch(line, loc))
	}
	for _, loc := range ipRe.FindAllStringSubmatchIndex(line, -1) {
		add(ipMatch(line, loc))
	}
	for _, loc := range pathRe.FindAllStringSubmatchIndex(line, -1) {
		add(pathMatch(line, loc))
	}
	for _, loc := range shaRe.FindAllStringIndex(line, -1) {
		add(shaMatch(line, loc))
	}
	// Kinds were added most specific first; keep each match that doesn't
	// overlap one kept before it.
	var out []Match
	for _, m := range all {
		clash := false
		for _, o := range out {
			if m.Start < o.End && o.Start < m.End {
				clash = true
				break
			}
		}
		if !clash {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// mk builds a match from byte offsets into line.
func mk(line string, kind Kind, b0, b1 int) Match {
	start := len([]rune(line[:b0]))
	text := line[b0:b1]
	return Match{Kind: kind, Text: text, Start: start, End: start + len([]rune(text))}
}

func urlMatch(line string, loc []int) (Match, bool) {
	end := loc[1]
	// Leave off punctuation that ends the sentence or closes a bracket
	// the URL didn't open.
	for end > loc[0] {
		s := line[loc[0]:end]
		c := s[len(s)-1]
		if strings.IndexByte(".,;:!?'\"*", c) >= 0 {
			end--
			continue
		}
		if open := map[byte]byte{')': '(', ']': '['}[c]; open != 0 && strings.Count(s, string(open)) < strings.Count(s, string(c)) {
			end--
			continue
		}
		break
	}
	m := mk(line, URL, loc[0], end)
	return m, !strings.HasSuffix(m.Text, "://")
}

func portMatch(line string, loc []int) (Match, bool) {
	port, _ := strconv.Atoi(line[loc[2]:loc[3]])
	if port == 0 || port > 65535 {
		return Match{}, false
	}
	m := mk(line, Port, loc[0], loc[1])
	m.Port = port
	return m, true
}

func ipMatch(line string, loc []int) (Match, bool) {
	// Not part of a longer dotted run, such as a version 1.2.3.4.5.
	if loc[0] > 0 && line[loc[0]-1] == '.' {
		return Match{}, false
	}
	if loc[1]+1 < len(line) && line[loc[1]] == '.' && line[loc[1]+1] >= '0' && line[loc[1]+1] <= '9' {
		return Match{}, false
	}
	for i := 1; i <= 4; i++ {
		if n, _ := strconv.Atoi(line[loc[2*i]:loc[2*i+1]]); n > 255 {
			return Match{}, false
		}
	}
	if loc[10] >= 0 {
		if p, _ := strconv.Atoi(line[loc[10]:loc[11]]); p == 0 || p > 65535 {
			return Match{}, false
		}
	}
	return mk(line, IP, loc[0], loc[1]), true
}

func pathMatch(line string, loc []int) (Match, bool) {
	end := loc[1]
	pathEnd := end
	lineNo := 0
	if loc[2] >= 0 {
		lineNo, _ = strconv.Atoi(line[loc[2]:loc[3]])
		pathEnd = loc[2] - 1
	}
	start := loc[0]
	p := line[start:pathEnd]
	// Dashes in front belong to an option, as in --file=x/y.
	for strings.HasPrefix(p, "-") {
		p = p[1:]
		start++
	}
	if lineNo == 0 {
		// A sentence's full stop isn't part of the path.
		for strings.HasSuffix(p, ".") && p != "." && p != ".." {
			p = p[:len(p)-1]
			pathEnd--
		}
		end = pathEnd
	}
	if p == "" || p == "/" || p == "." || p == ".." || p == "~" {
		return Match{}, false
	}
	if !strings.ContainsAny(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return Match{}, false // 1/2, 2024/01/02
	}
	if !strings.Contains(p, "/") {
		// A bare name needs an extension to look like a file: main.go,
		// not "word". The extension starts with a letter, so 1.2.3 isn't one.
		if !extRe.MatchString(p) {
			return Match{}, false
		}
	}
	m := mk(line, Path, start, end)
	m.Path, m.Line = p, lineNo
	return m, true
}

func shaMatch(line string, loc []int) (Match, bool) {
	s := line[loc[0]:loc[1]]
	// Hex words and plain numbers aren't hashes: a hash has both letters
	// and digits.
	if !strings.ContainsAny(s, "0123456789") || !strings.ContainsAny(s, "abcdef") {
		return Match{}, false
	}
	return mk(line, SHA, loc[0], loc[1]), true
}

// Alphabet is the letters labels are made of, easiest to type first.
const Alphabet = "asdfjklghqweruiotyzxcvbnmp"

// Max is the most labels there can be.
const Max = len(Alphabet) * len(Alphabet)

// Labels returns n labels of one or two letters, no label the start of
// another, shortest first. It returns at most Max labels.
func Labels(n int) []string {
	a := len(Alphabet)
	n = min(n, Max)
	if n <= 0 {
		return nil
	}
	// k single letters leave a-k letters to start pairs: k + (a-k)*a >= n.
	k := a
	if n > a {
		k = (a*a - n) / (a - 1)
	}
	out := make([]string, 0, n)
	for i := 0; i < k && len(out) < n; i++ {
		out = append(out, Alphabet[i:i+1])
	}
	for i := k; i < a && len(out) < n; i++ {
		for j := 0; j < a && len(out) < n; j++ {
			out = append(out, Alphabet[i:i+1]+Alphabet[j:j+1])
		}
	}
	return out
}
