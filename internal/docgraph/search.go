package docgraph

import (
	"sort"
	"strings"
	"unicode"
)

// Match is one row of a docs find answer: the document that satisfied the
// query, its compact discovery guidance, the best matching body line, and,
// when the raw hit was a superseded document, the subject it was resolved
// forward from.
type Match struct {
	Path         string
	Subject      string
	Description  string
	ResolvedFrom string
	Kind         Kind   `json:"kind"`
	Status       string `json:"status"`
	Domain       string `json:"domain,omitempty"`
	ReadWhen     string `json:"read_when"`
	SkipWhen     string `json:"skip_when"`
	Line         string `json:"line,omitempty"`
	// LineNumber is the 1-based file line of Line, 0 when there is none.
	LineNumber int `json:"line_number,omitempty"`
	// Score is the summed field weight of the query terms (see the weight
	// constants); a body-only hit scores one per term.
	Score int `json:"score"`
}

// FindResult is the whole answer to a docs find query. Matches is empty only
// when nothing matched, in which case Suggestions holds the closest subjects
// so the caller never presents a silent empty result.
type FindResult struct {
	Query        string
	Matches      []Match
	Suggestions  []string
	TotalMatches int  `json:"total_matches"`
	Truncated    bool `json:"truncated"`
	Limit        int  `json:"limit"`
	// AnyTerm is true when no document held every term and the matches come
	// from the any-term fallback.
	AnyTerm bool `json:"any_term,omitempty"`
}

// FindOptions narrows a search. An empty Status hides superseded documents
// (a superseded hit resolves forward to its successor); "all" keeps every
// status; any other value keeps only that status.
type FindOptions struct {
	Limit  int
	Domain string
	Topic  string
	Kind   string
	Status string
	// AnyTerm ranks documents matching any query term (more terms score
	// higher) instead of first requiring every term.
	AnyTerm bool
}

// Field weights, in the order the fields rank: a term found in the subject
// outweighs the same term in the title, keywords, read_when, question,
// verdict and finally the body.
const (
	weightSubjectExact = 10
	weightKeywordExact = 8
	weightSubject      = 7
	weightTitle        = 6
	weightKeyword      = 5
	weightReadWhen     = 4
	weightQuestion     = 3
	weightVerdict      = 2
	weightBody         = 1
)

// WeakScorePerTerm is the per-term score below which a best hit is weak: under
// it, the average term reached no keyword, title or subject (read_when,
// question, verdict or body only). Chosen on rzn (1,063 docs): on-topic
// queries score 5 to 10 per term ("flaky tests" 5, "backup restore" 8);
// misses score 1 to 4.5 ("kubernetes" 1, "disk space" 4 on the wrong doc,
// "prompt injection" 4 on a credential-injection survey).
const WeakScorePerTerm = 5

// Find runs a deterministic, bounded full-text search over subject, title,
// keywords, read_when, question, verdict and body. Each query term scores the
// weight of the best field it appears in, by its exact text or by its word
// stem (publish matches publication, expiry matches expire); a document's
// score is the sum. Multi-word queries require every term; when that yields
// nothing, or only weak hits (best score under WeakScorePerTerm per term), the
// search falls back to any term and ranks by score, best first. Ties break by
// terms matched, kind (doc, proposal, decision, evidence), then hub
// documents, then path. skip_when is guidance only and never a positive
// match.
//
// Options filter by domain, topic, kind and status; a non-positive limit uses
// DefaultFindLimit so no caller turns a worker-facing query into a tree dump.
func Find(corpus Corpus, query string, options FindOptions) FindResult {
	limit := options.Limit
	if limit <= 0 {
		limit = DefaultFindLimit
	}
	result := FindResult{Query: query, Limit: limit}
	terms := splitTerms(query)
	if len(terms) == 0 {
		return result
	}
	candidates := Corpus{}
	for _, doc := range corpus.Documents {
		if findFilterMatches(doc, options, false) {
			candidates.Documents = append(candidates.Documents, doc)
		}
	}

	scored := scoreDocuments(candidates, terms, !options.AnyTerm)
	if len(terms) > 1 && !options.AnyTerm && (len(scored) == 0 || bestScore(scored) < WeakScorePerTerm*len(terms)) {
		scored = scoreDocuments(candidates, terms, false)
	}
	result.AnyTerm = len(scored) > 0 && len(terms) > 1 && coveredTerms(scored) < len(terms)
	if options.AnyTerm {
		result.AnyTerm = len(scored) > 0
	}
	if len(scored) == 0 {
		result.Suggestions = suggestSubjects(corpus, terms)
		return result
	}

	parents := map[string]bool{}
	for _, doc := range corpus.Documents {
		if parent := strings.TrimSpace(doc.PartOf); parent != "" {
			parents[parent] = true
		}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].matched != scored[j].matched {
			return scored[i].matched > scored[j].matched
		}
		if ki, kj := kindRank(scored[i].doc.Kind), kindRank(scored[j].doc.Kind); ki != kj {
			return ki < kj
		}
		if hi, hj := parents[scored[i].doc.Subject], parents[scored[j].doc.Subject]; hi != hj {
			return hi
		}
		return scored[i].doc.Path < scored[j].doc.Path
	})

	resolver := NewResolver(corpus)
	seen := map[string]bool{}
	for _, hit := range scored {
		doc := hit.doc
		resolvedFrom := ""
		if options.Status == "" {
			if current, ok := resolver.ResolveCurrent(doc.Subject); ok {
				resolvedFrom = current.ResolvedFrom
				doc = current.Document
			}
			if isSuperseded(doc) || !findFilterMatches(doc, options, true) {
				continue
			}
		}
		key := strings.ToLower(strings.TrimSpace(doc.Subject))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(doc.Path))
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		result.TotalMatches++
		if len(result.Matches) >= limit {
			continue
		}
		bestLineText, bestLineIndex := bestLineAt(doc.Body, terms)
		bestLineNumber := 0
		if bestLineIndex >= 0 && doc.BodyLine > 0 {
			bestLineNumber = doc.BodyLine + bestLineIndex
		}
		result.Matches = append(result.Matches, Match{
			Path:         doc.Path,
			Subject:      doc.Subject,
			Description:  describe(doc),
			ResolvedFrom: resolvedFrom,
			Kind:         doc.Kind,
			Status:       doc.Status,
			Domain:       DeclaredDomain(doc),
			ReadWhen:     compactDiscoveryText(doc, "read_when"),
			SkipWhen:     compactDiscoveryText(doc, "skip_when"),
			Line:         bestLineText,
			LineNumber:   bestLineNumber,
			Score:        hit.score,
		})
	}
	result.Truncated = result.TotalMatches > len(result.Matches)
	return result
}

// findFilterMatches applies the domain, topic, kind and status filters.
// Before resolution (resolved false) the default status filter lets
// superseded documents through so they can resolve forward.
func findFilterMatches(doc Document, options FindOptions, resolved bool) bool {
	if options.Domain != "" && !strings.EqualFold(DeclaredDomain(doc), options.Domain) {
		return false
	}
	if options.Topic != "" && !containsFold(Topics(doc), options.Topic) {
		return false
	}
	if options.Kind != "" {
		want, ok := normalizeKind(options.Kind)
		if !ok || doc.Kind != want {
			return false
		}
	}
	switch status := strings.ToLower(strings.TrimSpace(options.Status)); status {
	case "", "all":
		return status == "all" || !resolved || !isSuperseded(doc)
	default:
		return strings.EqualFold(strings.TrimSpace(doc.Status), status)
	}
}

func isSuperseded(doc Document) bool {
	return strings.EqualFold(strings.TrimSpace(doc.Status), "superseded")
}

type scoredDoc struct {
	doc     Document
	score   int
	matched int
}

func bestScore(scored []scoredDoc) int {
	best := 0
	for _, hit := range scored {
		if hit.score > best {
			best = hit.score
		}
	}
	return best
}

// coveredTerms is the most query terms any one scored document holds.
func coveredTerms(scored []scoredDoc) int {
	best := 0
	for _, hit := range scored {
		if hit.matched > best {
			best = hit.matched
		}
	}
	return best
}

func scoreDocuments(corpus Corpus, terms []string, requireAll bool) []scoredDoc {
	var scored []scoredDoc
	for _, doc := range corpus.Documents {
		fields := searchFieldsOf(doc)
		total, matchedTerms := 0, 0
		for _, term := range terms {
			if termScore := fields.score(term); termScore > 0 {
				matchedTerms++
				total += termScore
			}
		}
		if total == 0 || (requireAll && matchedTerms < len(terms)) {
			continue
		}
		scored = append(scored, scoredDoc{doc: doc, score: total, matched: matchedTerms})
	}
	return scored
}

// searchFields holds a document's lower-cased searchable text and, built on
// first use, the word stems of each field.
type searchFields struct {
	subject, title, readWhen, question, verdict, body string
	keywords                                          []string
	stems                                             map[string]map[string]bool
}

func searchFieldsOf(doc Document) *searchFields {
	fields := &searchFields{
		subject:  strings.ToLower(strings.TrimSpace(doc.Subject)),
		title:    strings.ToLower(describeTitle(doc)),
		readWhen: strings.ToLower(discoveryText(doc, "read_when")),
		question: strings.ToLower(discoveryText(doc, "question")),
		verdict:  strings.ToLower(discoveryText(doc, "verdict")),
		body:     strings.ToLower(doc.Body),
	}
	for _, keyword := range doc.Keywords {
		if keyword = strings.ToLower(strings.TrimSpace(keyword)); keyword != "" {
			fields.keywords = append(fields.keywords, keyword)
		}
	}
	return fields
}

// bodyRepeats is how often a term must recur in the body for a body-only hit
// to score weightBody+1: a document that keeps returning to a term outranks
// one that mentions it once.
const bodyRepeats = 5

func (f *searchFields) score(term string) int {
	exact := f.exactScore(term)
	if exact >= weightKeyword {
		return exact
	}
	if stemmed := f.stemScore(StemWord(term)); stemmed > exact {
		return stemmed
	}
	if exact == weightBody && strings.Count(f.body, term) >= bodyRepeats {
		return weightBody + 1
	}
	return exact
}

func (f *searchFields) exactScore(term string) int {
	if f.subject == term {
		return weightSubjectExact
	}
	for _, keyword := range f.keywords {
		if keyword == term {
			return weightKeywordExact
		}
	}
	switch {
	case strings.Contains(f.subject, term):
		return weightSubject
	case strings.Contains(f.title, term):
		return weightTitle
	}
	for _, keyword := range f.keywords {
		if strings.Contains(keyword, term) {
			return weightKeyword
		}
	}
	switch {
	case strings.Contains(f.readWhen, term):
		return weightReadWhen
	case strings.Contains(f.question, term):
		return weightQuestion
	case strings.Contains(f.verdict, term):
		return weightVerdict
	case strings.Contains(f.body, term):
		return weightBody
	}
	return 0
}

// stemScore is the weight of the best field holding a word with the given
// stem. A word's stem is a prefix of the word, so a field without the stem as
// text is skipped without tokenizing it.
func (f *searchFields) stemScore(stem string) int {
	if len(stem) < minStem {
		return 0
	}
	if f.stemIn("subject", f.subject, stem) {
		return weightSubject
	}
	if f.stemIn("title", f.title, stem) {
		return weightTitle
	}
	for _, keyword := range f.keywords {
		if f.stemIn("keyword:"+keyword, keyword, stem) {
			return weightKeyword
		}
	}
	for _, field := range []struct {
		name, text string
		weight     int
	}{{"read_when", f.readWhen, weightReadWhen}, {"question", f.question, weightQuestion}, {"verdict", f.verdict, weightVerdict}, {"body", f.body, weightBody}} {
		if f.stemIn(field.name, field.text, stem) {
			return field.weight
		}
	}
	return 0
}

func (f *searchFields) stemIn(name, text, stem string) bool {
	if !strings.Contains(text, stem) {
		return false
	}
	set, ok := f.stems[name]
	if !ok {
		set = map[string]bool{}
		for _, word := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			set[StemWord(word)] = true
		}
		if f.stems == nil {
			f.stems = map[string]map[string]bool{}
		}
		f.stems[name] = set
	}
	return set[stem]
}

// minStem is the shortest stem the stemmer returns; a shorter root would
// match unrelated words.
const minStem = 4

var (
	inflectionSuffixes = []string{"ing", "ed", "es", "s"}
	derivationSuffixes = []string{"ication", "ations", "ation", "ments", "ment", "ness", "ity", "ency", "ence", "ancy", "ance", "ent", "ant", "ish", "ion", "ers", "er", "ly", "y", "e"}
)

// StemWord reduces a lower-case word to a rough root by stripping common
// inflection and derivation suffixes, so publish, publishes and publication
// meet at "publ", expire, expiry and expiration at "expir", and concurrent and
// concurrency at "concurr". It is deliberately small: a stem is never shorter
// than minStem characters, so short words stay whole.
func StemWord(word string) string {
	word = strings.ToLower(word)
	if len(word) <= minStem {
		return word
	}
	if strings.HasSuffix(word, "ies") && len(word)-3+1 >= minStem {
		word = word[:len(word)-3] + "y"
	} else if !strings.HasSuffix(word, "ss") && !strings.HasSuffix(word, "us") && !strings.HasSuffix(word, "is") {
		word = stripFirst(word, inflectionSuffixes)
	}
	for pass := 0; pass < 2; pass++ {
		word = stripFirst(word, derivationSuffixes)
	}
	if len(word) >= minStem+2 && strings.HasSuffix(word, "at") {
		word = word[:len(word)-2]
	}
	return word
}

// stripFirst removes the first listed suffix that leaves at least minStem
// characters.
func stripFirst(word string, suffixes []string) string {
	for _, suffix := range suffixes {
		if strings.HasSuffix(word, suffix) && len(word)-len(suffix) >= minStem {
			return word[:len(word)-len(suffix)]
		}
	}
	return word
}

// describeTitle is the front-matter title or the first heading.
func describeTitle(doc Document) string {
	if title := scalar(doc.Raw["title"]); title != "" {
		return title
	}
	return firstHeading(doc.Body)
}

// bestLine returns the body line holding the most query terms, trimmed.
func bestLine(body string, terms []string) string {
	text, _ := bestLineAt(body, terms)
	return text
}

// bestLineAt is bestLine plus the 0-based index of the line within body, or
// -1 when no line holds a term.
func bestLineAt(body string, terms []string) (string, int) {
	best, bestCount, bestIndex := "", 0, -1
	for index, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		count := 0
		for _, term := range terms {
			if strings.Contains(lower, term) {
				count++
			}
		}
		if count > bestCount {
			best, bestCount, bestIndex = trimmed, count, index
			if count == len(terms) {
				break
			}
		}
	}
	if runes := []rune(best); len(runes) > 200 {
		best = string(runes[:200]) + "…"
	}
	return best, bestIndex
}

func describe(doc Document) string {
	if title := scalar(doc.Raw["title"]); title != "" {
		return title
	}
	if heading := firstHeading(doc.Body); heading != "" {
		return heading
	}
	if readWhen := discoveryText(doc, "read_when"); readWhen != "" {
		return readWhen
	}
	return doc.Subject
}

func discoveryText(doc Document, field string) string {
	return strings.Join(strings.Fields(scalar(doc.Raw[field])), " ")
}

func compactDiscoveryText(doc Document, field string) string {
	text := discoveryText(doc, field)
	if text == "" {
		return ""
	}
	words := strings.Fields(text)
	const maxWords = 24
	if len(words) > maxWords {
		return strings.Join(words[:maxWords], " ") + "…"
	}
	const maxCharacters = 220
	if runes := []rune(text); len(runes) > maxCharacters {
		return string(runes[:maxCharacters]) + "…"
	}
	return text
}

func suggestSubjects(corpus Corpus, terms []string) []string {
	type candidate struct {
		subject string
		shared  int
		near    int
	}
	var candidates []candidate
	for _, doc := range corpus.Documents {
		subject := strings.TrimSpace(doc.Subject)
		if subject == "" {
			continue
		}
		shared := sharedTermCount(doc, terms)
		near := bestEditDistance(subject, terms)
		candidates = append(candidates, candidate{subject: subject, shared: shared, near: near})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].shared != candidates[j].shared {
			return candidates[i].shared > candidates[j].shared
		}
		if candidates[i].near != candidates[j].near {
			return candidates[i].near < candidates[j].near
		}
		return candidates[i].subject < candidates[j].subject
	})
	var suggestions []string
	for _, item := range candidates {
		suggestions = append(suggestions, item.subject)
		if len(suggestions) == 3 {
			break
		}
	}
	return suggestions
}

func sharedTermCount(doc Document, terms []string) int {
	fields := append([]string{doc.Subject}, doc.Keywords...)
	fields = append(fields, discoveryText(doc, "read_when"))
	haystack := strings.ToLower(strings.Join(fields, " "))
	count := 0
	for _, term := range terms {
		if strings.Contains(haystack, term) {
			count++
		}
	}
	return count
}

func bestEditDistance(subject string, terms []string) int {
	subject = strings.ToLower(subject)
	best := editDistance(subject, strings.Join(terms, " "))
	for _, term := range terms {
		if distance := editDistance(subject, term); distance < best {
			best = distance
		}
	}
	return best
}

func splitTerms(query string) []string {
	fields := strings.Fields(strings.ToLower(query))
	var terms []string
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field != "" {
			terms = append(terms, field)
		}
	}
	return terms
}

func headings(body string) []string {
	var result []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			result = append(result, strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
		}
	}
	return result
}

func firstHeading(body string) string {
	for _, heading := range headings(body) {
		if heading != "" {
			return heading
		}
	}
	return ""
}

func kindRank(kind Kind) int {
	switch kind {
	case KindCanonical, KindDoc:
		return 0
	case KindSpec, KindProposal:
		return 1
	case KindDecision:
		return 2
	default:
		return 3
	}
}

func editDistance(a, b string) int {
	ar := []rune(a)
	br := []rune(b)
	previous := make([]int, len(br)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		current := make([]int, len(br)+1)
		current[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			current[j] = minInt(minInt(current[j-1]+1, previous[j]+1), previous[j-1]+cost)
		}
		previous = current
	}
	return previous[len(br)]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
