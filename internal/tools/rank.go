package tools

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// SearchDocument is one tool as the BM25 ranker sees it.
// Text holds description and parameter names/descriptions; Name is scored separately.
type SearchDocument struct {
	Name          string
	Text          string
	NamespaceText string
}

// BM25 权重与 pi ranking.ts 同源：字段权重 name=3、namespace=0.5、正文按词频饱和。
const (
	bm25K1         = 1.2
	bm25B          = 0.75
	bm25NameWeight = 3.0
	bm25NamespaceW = 0.5
)

var (
	camelLowerUpper = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	camelUpperLower = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

// RankDocuments 用 Okapi BM25 对工具名、正文、namespace 文本排序，返回最多 limit 个名字（高分优先，同分保序）。
// 命中更多 query 词的文档排在仅高分但覆盖少的前面；精确名查询置顶；局部名（最后一个 __ 段）完整命中加全 bonus。
func RankDocuments(query string, documents []SearchDocument, limit int) []string {
	queryTerms := uniqueStrings(tokenize(query))
	if len(queryTerms) == 0 || len(documents) == 0 || limit <= 0 {
		return nil
	}
	indexed := make([]indexedDoc, 0, len(documents))
	textLenSum := 0
	for _, d := range documents {
		idx := indexDocument(d)
		indexed = append(indexed, idx)
		textLenSum += idx.textLength
	}
	avgLen := float64(textLenSum) / float64(len(indexed))
	if avgLen <= 0 {
		avgLen = 1
	}
	idf := make(map[string]float64, len(queryTerms))
	for _, term := range queryTerms {
		freq := 0
		for _, d := range indexed {
			if d.nameTerms[term] || d.textCounts[term] > 0 || d.namespaceTerms[term] {
				freq++
			}
		}
		idf[term] = math.Log(1 + (float64(len(indexed))-float64(freq)+0.5)/(float64(freq)+0.5))
	}
	fullNameBonus := 0.0
	for _, v := range idf {
		fullNameBonus += v
	}
	querySet := toSet(queryTerms)
	exactQuery := normalizeName(query)
	type hit struct {
		name    string
		score   float64
		covered int
		exact   bool
	}
	matches := make([]hit, 0, len(indexed))
	for _, d := range indexed {
		norm := bm25K1 * (1 - bm25B + bm25B*float64(d.textLength)/avgLen)
		score, covered := 0.0, 0
		for _, term := range queryTerms {
			count := d.textCounts[term]
			weight := float64(count) * (bm25K1 + 1) / (float64(count) + norm)
			if d.nameTerms[term] {
				weight += bm25NameWeight
			}
			if d.namespaceTerms[term] {
				weight += bm25NamespaceW
			}
			if weight > 0 {
				covered++
			}
			score += idf[term] * weight
		}
		if score == 0 {
			continue
		}
		if len(d.localNameTerms) > 0 && allInSet(d.localNameTerms, querySet) {
			score += fullNameBonus
		}
		matches = append(matches, hit{name: d.name, score: score, covered: covered, exact: isExactNameQuery(exactQuery, d.name)})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.exact != b.exact {
			return a.exact
		}
		if a.covered != b.covered {
			return a.covered > b.covered
		}
		return a.score > b.score
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.name)
	}
	return out
}

type indexedDoc struct {
	name           string
	nameTerms      map[string]bool
	localNameTerms []string
	textCounts     map[string]int
	textLength     int
	namespaceTerms map[string]bool
}

func indexDocument(d SearchDocument) indexedDoc {
	counts := map[string]int{}
	for _, term := range tokenize(d.Text) {
		counts[term]++
	}
	length := 0
	for _, n := range counts {
		length += n
	}
	segments := strings.Split(d.Name, "__")
	return indexedDoc{
		name:           d.Name,
		nameTerms:      toSet(tokenize(d.Name)),
		localNameTerms: uniqueStrings(tokenize(segments[len(segments)-1])),
		textCounts:     counts,
		textLength:     length,
		namespaceTerms: toSet(tokenize(d.NamespaceText)),
	}
}

var stopWords = toSet([]string{
	"a", "an", "and", "are", "as", "at", "be", "by", "for", "from",
	"in", "is", "it", "of", "on", "or", "that", "the", "this", "to", "with",
})

// tokenize 做 camelCase 切分、大小写归一、标识符分隔符切分、停用词剔除与简单单数化；
// 连续 CJK 字串再切单字与相邻双字，兼顾中文查询（不依赖分词库）。
func tokenize(text string) []string {
	s := camelLowerUpper.ReplaceAllString(text, "$1 $2")
	s = camelUpperLower.ReplaceAllString(s, "$1 $2")
	s = strings.ToLower(s)
	var out []string
	var buf []rune
	flush := func() {
		if len(buf) == 0 {
			return
		}
		word := string(buf)
		first := buf[0]
		buf = buf[:0]
		if isCJK(first) {
			runes := []rune(word)
			for i, r := range runes {
				out = append(out, string(r))
				if i+1 < len(runes) {
					out = append(out, string(runes[i:i+2]))
				}
			}
			return
		}
		if !stopWords[word] {
			out = append(out, stem(word))
		}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf = append(buf, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// isCJK 判定首字符是否属中日韩统一表意文字（单字+双字切分）。
func isCJK(r rune) bool { return unicode.Is(unicode.Han, r) }

// stem 朴素单数化：issues→issue、searches→search，让自然查询命中复数工具名/描述。
func stem(term string) string {
	if len(term) > 4 && strings.HasSuffix(term, "ies") {
		return term[:len(term)-3] + "y"
	}
	if len(term) > 4 && esSuffix.MatchString(term) {
		return term[:len(term)-2]
	}
	if len(term) > 3 && strings.HasSuffix(term, "s") && !strings.HasSuffix(term, "ss") {
		return term[:len(term)-1]
	}
	return term
}

var esSuffix = regexp.MustCompile(`(ches|shes|sses|xes|zes)$`)

func normalizeName(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '$' {
			return r
		}
		return '_'
	}, strings.ToLower(strings.TrimSpace(name)))
}

// isExactNameQuery 判断 query 是否恰为工具全名或 __ 后的局部名。
func isExactNameQuery(query, name string) bool {
	if query == "" {
		return false
	}
	norm := normalizeName(name)
	return norm == query || strings.HasSuffix(norm, "__"+query)
}

// ToolSearchText 收集描述与参数名/描述（沿局部 $ref、combinator 与 items 走，带环检测），
// 供 BM25 正文索引；工具名由 SearchDocument.Name 单独计权。
func ToolSearchText(d ToolDef) string {
	root := d.Parameters
	var parts []string
	if strings.TrimSpace(d.Description) != "" {
		parts = append(parts, d.Description)
	}
	schemaText(root, root, &parts, map[string]bool{}, 0)
	return strings.Join(parts, " ")
}

func schemaText(schema, root any, parts *[]string, seen map[string]bool, depth int) {
	m, ok := schema.(map[string]any)
	if !ok || depth > 8 {
		return
	}
	if ref, ok := m["$ref"].(string); ok && ref != "" && !seen[ref] {
		if target := resolveLocalRef(ref, root); target != nil {
			seen[ref] = true
			schemaText(target, root, parts, seen, depth+1)
		}
	}
	if desc, ok := m["description"].(string); ok && desc != "" {
		*parts = append(*parts, desc)
	}
	if props, ok := m["properties"].(map[string]any); ok {
		for name, prop := range props {
			*parts = append(*parts, name)
			schemaText(prop, root, parts, seen, depth+1)
		}
	}
	schemaText(m["items"], root, parts, seen, depth+1)
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if variants, ok := m[key].([]any); ok {
			for _, v := range variants {
				schemaText(v, root, parts, seen, depth+1)
			}
		}
	}
}

func resolveLocalRef(ref string, root any) any {
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	return cur
}

func toSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, s := range items {
		out[s] = true
	}
	return out
}

func uniqueStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func allInSet(items []string, set map[string]bool) bool {
	for _, s := range items {
		if !set[s] {
			return false
		}
	}
	return true
}
