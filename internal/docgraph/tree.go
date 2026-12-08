package docgraph

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// TreeDomain is one line of the docs tree: a domain, how many documents it
// holds and its one-line scope (or, without one, its busiest topics).
type TreeDomain struct {
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Documents int      `json:"documents"`
	Covers    string   `json:"covers,omitempty"`
	TopTopics []string `json:"top_topics,omitempty"`
}

// DocsTree is the compact layout of the docs home: one entry per domain.
// It is what an agent reads when search misses, to know where to dig.
type DocsTree struct {
	Home      string       `json:"home"`
	Documents int          `json:"documents"`
	Domains   []TreeDomain `json:"domains"`
	// TopLevel counts documents directly in the home or outside every
	// configured domain.
	TopLevel int `json:"top_level"`
}

// TreeEntry is one document in an expanded domain.
type TreeEntry struct {
	Subject string `json:"subject"`
	Path    string `json:"path"`
	Kind    Kind   `json:"kind"`
	Status  string `json:"status,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// TreeGroup is the documents of one first topic; More counts the ones past
// the per-topic limit.
type TreeGroup struct {
	Topic     string      `json:"topic"`
	Documents []TreeEntry `json:"documents"`
	More      int         `json:"more,omitempty"`
}

// DomainTreeTopicLimit caps each topic of an expanded domain unless one topic
// is asked for, so even the largest domain stays a page.
const DomainTreeTopicLimit = 10

// TreeFolder is a subfolder of a domain holding managed documents.
type TreeFolder struct {
	Path      string `json:"path"`
	Documents int    `json:"documents"`
}

// DomainTree expands one domain one level: its subfolders, its live
// documents grouped by first topic, and counts of what was left out
// (evidence is reached through the findings page).
type DomainTree struct {
	Domain     TreeDomain   `json:"domain"`
	Findings   string       `json:"findings,omitempty"`
	Folders    []TreeFolder `json:"folders,omitempty"`
	Groups     []TreeGroup  `json:"groups"`
	Evidence   int          `json:"evidence"`
	Superseded int          `json:"superseded"`
	Done       int          `json:"implemented_proposals"`
}

// treeDomains lists the domains in display order and files each titled
// document under one; documents outside every domain land under "".
func treeDomains(corpus Corpus, cfg Config) ([]string, map[string][]Document) {
	domains := append([]string{}, cfg.Domains...)
	byDomain := map[string][]Document{}
	known := map[string]bool{}
	for _, domain := range domains {
		known[domain] = true
	}
	for _, doc := range corpus.Documents {
		if doc.Subject == "" {
			continue
		}
		domain := DeclaredDomain(doc)
		if !cfg.Shaped() && domain != "" && !known[domain] {
			known[domain] = true
			domains = append(domains, domain)
		}
		if !known[domain] {
			domain = ""
		}
		byDomain[domain] = append(byDomain[domain], doc)
	}
	if !cfg.Shaped() {
		sort.Strings(domains)
	}
	return domains, byDomain
}

// BuildTree summarises the docs home in one entry per domain.
func BuildTree(corpus Corpus, cfg Config) DocsTree {
	domains, byDomain := treeDomains(corpus, cfg)
	tree := DocsTree{Home: DocsSystemRoot, Domains: []TreeDomain{}, TopLevel: len(byDomain[""])}
	tree.Documents = tree.TopLevel
	for _, domain := range domains {
		entry := treeDomain(domain, byDomain[domain], cfg)
		tree.Documents += entry.Documents
		tree.Domains = append(tree.Domains, entry)
	}
	return tree
}

func treeDomain(domain string, docs []Document, cfg Config) TreeDomain {
	entry := TreeDomain{Name: domain, Path: DocsSystemRoot + "/" + domain + "/", Documents: len(docs), Covers: cfg.Covers[domain]}
	if entry.Covers == "" {
		entry.TopTopics = topTopics(docs, 3)
	}
	return entry
}

// topTopics names the most used first topics, busiest first.
func topTopics(docs []Document, limit int) []string {
	counts := map[string]int{}
	for _, doc := range docs {
		if topics := Topics(doc); len(topics) > 0 {
			counts[strings.ToLower(topics[0])]++
		}
	}
	topics := make([]string, 0, len(counts))
	for topic := range counts {
		topics = append(topics, topic)
	}
	sort.Slice(topics, func(i, j int) bool {
		if counts[topics[i]] != counts[topics[j]] {
			return counts[topics[i]] > counts[topics[j]]
		}
		return topics[i] < topics[j]
	})
	if len(topics) > limit {
		topics = topics[:limit]
	}
	for i, topic := range topics {
		topics[i] = fmt.Sprintf("%s %d", topic, counts[topic])
	}
	return topics
}

// Render prints the tree: one line per domain.
func (t DocsTree) Render() string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s/ %d docs; map %s; expand one: tusker docs tree --domain <name>\n", t.Home, t.Documents, IndexRelPath)
	for _, domain := range t.Domains {
		fmt.Fprintf(&builder, "  %s/ %d: %s\n", domain.Name, domain.Documents, domain.scope())
	}
	if t.TopLevel > 0 {
		fmt.Fprintf(&builder, "  (top level) %d\n", t.TopLevel)
	}
	return builder.String()
}

func (d TreeDomain) scope() string {
	if d.Covers != "" {
		return d.Covers
	}
	if len(d.TopTopics) > 0 {
		return "topics " + strings.Join(d.TopTopics, ", ")
	}
	return "no topics"
}

// BuildDomainTree expands one domain, hub documents first within each kind.
// A topic narrows it to that first topic and lifts the per-topic limit. It
// fails for a domain the tree does not list.
func BuildDomainTree(corpus Corpus, cfg Config, domain, topic string) (DomainTree, error) {
	domains, byDomain := treeDomains(corpus, cfg)
	name := ""
	for _, candidate := range domains {
		if strings.EqualFold(candidate, strings.Trim(strings.TrimSpace(domain), "/")) {
			name = candidate
		}
	}
	if name == "" {
		return DomainTree{}, fmt.Errorf("no domain %q; domains: %s", domain, strings.Join(domains, ", "))
	}
	docs := byDomain[name]
	tree := DomainTree{Domain: treeDomain(name, docs, cfg), Groups: []TreeGroup{}}
	topic = strings.ToLower(strings.TrimSpace(topic))
	parents := map[string]bool{}
	for _, doc := range corpus.Documents {
		if parent := strings.TrimSpace(doc.PartOf); parent != "" {
			parents[parent] = true
		}
	}
	folders := map[string]int{}
	groups := map[string][]TreeEntry{}
	for _, doc := range docs {
		if folder := strings.TrimPrefix(path.Dir(doc.Path), DocsSystemRoot+"/"); folder != name && folder != "domains/"+name && folder != DocsSystemRoot {
			folders[folder]++
		}
		status := strings.ToLower(strings.TrimSpace(doc.Status))
		switch {
		case isFindingsPage(doc):
			tree.Findings = doc.Path
			continue
		case isSuperseded(doc):
			tree.Superseded++
			continue
		case doc.Kind == KindEvidence:
			tree.Evidence++
			continue
		case (doc.Kind == KindProposal || doc.Kind == KindSpec) && status == "implemented":
			tree.Done++
			continue
		}
		group := "other"
		if topics := Topics(doc); len(topics) > 0 && containsFold(cfg.Topics, topics[0]) {
			group = strings.ToLower(topics[0])
		}
		groups[group] = append(groups[group], TreeEntry{Subject: doc.Subject, Path: doc.Path, Kind: doc.Kind, Status: doc.Status, Summary: treeSummary(doc)})
	}
	for _, folder := range sortedKeysInt(folders) {
		tree.Folders = append(tree.Folders, TreeFolder{Path: DocsSystemRoot + "/" + folder + "/", Documents: folders[folder]})
	}
	for _, first := range append(append([]string{}, cfg.Topics...), "other") {
		first = strings.ToLower(first)
		members := groups[first]
		if len(members) == 0 || (topic != "" && topic != first) {
			continue
		}
		sort.SliceStable(members, func(i, j int) bool {
			if ki, kj := kindRank(members[i].Kind), kindRank(members[j].Kind); ki != kj {
				return ki < kj
			}
			if hi, hj := parents[members[i].Subject], parents[members[j].Subject]; hi != hj {
				return hi
			}
			return members[i].Subject < members[j].Subject
		})
		group := TreeGroup{Topic: first, Documents: members}
		if topic == "" && len(members) > DomainTreeTopicLimit {
			group.Documents, group.More = members[:DomainTreeTopicLimit], len(members)-DomainTreeTopicLimit
		}
		tree.Groups = append(tree.Groups, group)
	}
	if topic != "" && len(tree.Groups) == 0 {
		return tree, fmt.Errorf("domain %s has no live documents with first topic %q", name, topic)
	}
	return tree, nil
}

func sortedKeysInt(values map[string]int) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// treeSummary is the front-matter summary, else the title or first heading
// when it says more than the subject, else read_when; at most 16 words.
func treeSummary(doc Document) string {
	text := discoveryText(doc, "summary")
	if text == "" {
		title := strings.Join(strings.Fields(describeTitle(doc)), " ")
		if normalizeWords(title) != normalizeWords(doc.Subject) {
			text = title
		}
	}
	if text == "" {
		text = discoveryText(doc, "read_when")
	}
	words := strings.Fields(text)
	const maxWords = 16
	if len(words) > maxWords {
		return strings.Join(words[:maxWords], " ") + "…"
	}
	return text
}

func normalizeWords(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}), " ")
}

// Render prints the expanded domain: header, findings, folders, then each
// topic's documents one per line.
func (t DomainTree) Render() string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s %d docs: %s\n", t.Domain.Path, t.Domain.Documents, t.Domain.scope())
	if t.Findings != "" {
		fmt.Fprintf(&builder, "Findings (evidence index): %s\n", t.Findings)
	}
	if len(t.Folders) > 0 {
		parts := make([]string, 0, len(t.Folders))
		for _, folder := range t.Folders {
			parts = append(parts, fmt.Sprintf("%s %d", folder.Path, folder.Documents))
		}
		fmt.Fprintf(&builder, "Folders: %s\n", strings.Join(parts, ", "))
	}
	for _, group := range t.Groups {
		fmt.Fprintf(&builder, "%s (%d)\n", group.Topic, len(group.Documents)+group.More)
		for _, entry := range group.Documents {
			line := fmt.Sprintf("  %s [%s", entry.Subject, entry.Kind)
			if entry.Status != "" {
				line += " " + entry.Status
			}
			line += "]"
			if entry.Summary != "" {
				line += " " + entry.Summary
			}
			builder.WriteString(line + "\n")
		}
		if group.More > 0 {
			fmt.Fprintf(&builder, "  … %d more: tusker docs tree --domain %s --topic %s\n", group.More, t.Domain.Name, group.Topic)
		}
	}
	var hidden []string
	for _, count := range []struct {
		n    int
		what string
	}{{t.Evidence, "evidence (see findings)"}, {t.Superseded, "superseded"}, {t.Done, "implemented proposals"}} {
		if count.n > 0 {
			hidden = append(hidden, fmt.Sprintf("%d %s", count.n, count.what))
		}
	}
	if len(hidden) > 0 {
		fmt.Fprintf(&builder, "Not listed: %s. Search inside: tusker docs find <terms> --domain %s\n", strings.Join(hidden, ", "), t.Domain.Name)
	}
	return builder.String()
}
