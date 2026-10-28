package trafficmcp

import (
	"html"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Street-name matching. Intersection names are compared street by street,
// in any order ("Adderley St & Hout St" matches "Hout Street / Adderley
// Street"), after folding case, accents, punctuation and common
// abbreviations.

var streetSeparators = regexp.MustCompile(`(?i)\s*(?:/|\\|&|\+|\||;|,|@|\s+-\s+|\s+–\s+|\s+and\s+|\s+at\s+|\s+x\s+|\s+cnr\.?\s+|\s+corner\s+|\s+with\s+)\s*`)

// streetTypes maps abbreviations to the street type they stand for.
var streetTypes = map[string]string{
	"st": "street", "str": "street", "street": "street",
	"rd": "road", "road": "road",
	"ave": "avenue", "av": "avenue", "avenue": "avenue",
	"blvd": "boulevard", "bvd": "boulevard", "boulevard": "boulevard",
	"dr": "drive", "drv": "drive", "drive": "drive",
	"ln": "lane", "lane": "lane",
	"cres": "crescent", "cr": "crescent", "crescent": "crescent",
	"pl": "place", "place": "place",
	"hwy": "highway", "highway": "highway",
	"sq": "square", "square": "square",
	"tce": "terrace", "terrace": "terrace",
	"cl": "close", "close": "close",
	"wy": "way", "way": "way",
	"pde": "parade", "parade": "parade",
	"fwy": "freeway", "freeway": "freeway",
	"ct": "court", "court": "court",
	"mall": "mall", "circle": "circle", "cir": "circle",
}

var otherWords = map[string]string{
	"n": "north", "s": "south", "e": "east", "w": "west",
	"nth": "north", "sth": "south",
	"upr": "upper", "lwr": "lower", "lr": "lower", "up": "upper",
	"mt": "mount", "ext": "extension",
}

var remarks = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)

// splitStreets splits an intersection name into its streets, ignoring
// remarks in brackets.
func splitStreets(name string) []string {
	name = remarks.ReplaceAllString(html.UnescapeString(html.UnescapeString(name)), " ")
	var out []string
	for _, p := range streetSeparators.Split(name, -1) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// street is a normalised street name: Full has every word, Core drops
// the street type ("Bree Street" → "bree").
type street struct {
	Full string
	Core string
}

func normStreet(s string) street {
	s = html.UnescapeString(s)
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r), r == '\'', r == '’', r == '`':
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	// Initials are one word: "D.F. Malan" = "DF Malan".
	var words []string
	initials := false // the last word is single letters joined
	for _, w := range strings.Fields(b.String()) {
		single := len([]rune(w)) == 1 && unicode.IsLetter([]rune(w)[0])
		if single && initials {
			words[len(words)-1] += w
			continue
		}
		words = append(words, w)
		initials = single
	}
	var full, core []string
	for i, w := range words {
		if (w == "st" || w == "ste") && i == 0 && len(words) > 1 {
			w = "saint" // St George's Mall
		}
		if o, ok := otherWords[w]; ok && len(words) > 1 {
			w = o
		}
		if t, ok := streetTypes[w]; ok && i > 0 {
			full = append(full, t)
			continue
		}
		full = append(full, w)
		core = append(core, w)
	}
	if len(core) == 0 {
		core = full
	}
	return street{Full: strings.Join(full, " "), Core: strings.Join(core, " ")}
}

// streetSimilarity is 1 for the same street, 0.9 when only the street type
// differs or is missing, and otherwise a string similarity of the core
// names scaled below that (0 under 0.8).
func streetSimilarity(a, b street) float64 {
	switch {
	case a.Full == b.Full:
		return 1
	case a.Core == b.Core:
		return 0.9
	}
	r := similarity(a.Core, b.Core)
	if r < 0.8 {
		return 0
	}
	return r * 0.85
}

// NameScore compares two intersection names: the best one-to-one pairing
// of their streets, averaged over the longer list, so a name with a
// missing street scores at most 0.5 or 0.67.
func NameScore(a, b string) float64 {
	sa, sb := splitStreets(a), splitStreets(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	na, nb := make([]street, len(sa)), make([]street, len(sb))
	for i, s := range sa {
		na[i] = normStreet(s)
	}
	for i, s := range sb {
		nb[i] = normStreet(s)
	}
	if len(na) > len(nb) {
		na, nb = nb, na
	}
	best := 0.0
	used := make([]bool, len(nb))
	var try func(i int, sum float64)
	try = func(i int, sum float64) {
		if i == len(na) {
			best = max(best, sum)
			return
		}
		for j := range nb {
			if !used[j] {
				used[j] = true
				try(i+1, sum+streetSimilarity(na[i], nb[j]))
				used[j] = false
			}
		}
	}
	if len(nb) <= 6 {
		try(0, 0)
	}
	return best / float64(len(nb))
}

// similarity is 1 - the Levenshtein distance over the longer length.
func similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 && len(rb) == 0 {
		return 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(rb)])/float64(max(len(ra), len(rb)))
}

// sameStreet reports whether two street names are the same street.
func sameStreet(a, b string) float64 {
	return streetSimilarity(normStreet(a), normStreet(b))
}

func sortedStrings(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
