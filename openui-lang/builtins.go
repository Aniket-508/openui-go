package openuilang

// The built-in functions of spec §3.4, except @Each, which the evaluator
// runs on unevaluated args. Each one follows lang-core's implementation
// (parser/builtins.ts) on raw, uncoerced args, JavaScript semantics included.

import (
	"bytes"
	"math"
	"slices"
	"strings"
	"unicode"
)

// callBuiltin runs built-in function name on its args by param name. It
// reports false when name is not an eagerly evaluated built-in function.
func callBuiltin(name string, args *Map) (Value, bool) {
	arg := func(param string) Value {
		v, _ := args.Get(param)
		return v
	}
	switch name {
	case "Count":
		items, _ := arg("array").(List)
		return Number(len(items)), true
	case "First":
		if items, _ := arg("array").(List); len(items) > 0 {
			return items[0], true
		}
		return nil, true
	case "Last":
		if items, _ := arg("array").(List); len(items) > 0 {
			return items[len(items)-1], true
		}
		return nil, true
	case "Sum":
		items, _ := arg("numbers").(List)
		return Number(sum(items)), true
	case "Avg":
		if items, _ := arg("numbers").(List); len(items) > 0 {
			return Number(sum(items) / float64(len(items))), true
		}
		return Number(0), true
	case "Min":
		return Number(fold(arg("numbers"), math.Min)), true
	case "Max":
		return Number(fold(arg("numbers"), math.Max)), true
	case "Sort":
		array := arg("array")
		items, ok := array.(List)
		if !ok {
			return array, true
		}
		return sortBy(items, textArg(arg("field"), ""), textArg(arg("direction"), "asc") == "desc"), true
	case "Filter":
		items, ok := arg("array").(List)
		if !ok {
			return List{}, true
		}
		return filter(items, textArg(arg("field"), ""), textArg(arg("operator"), "=="), arg("value")), true
	case "Round":
		decimals := 0.0
		if d := arg("decimals"); d != nil {
			decimals = toNumber(d)
		}
		factor := math.Pow(10, decimals)
		return elementwise(arg("number"), func(n float64) float64 { return jsRound(n*factor) / factor }), true
	case "Abs":
		return elementwise(arg("number"), math.Abs), true
	case "Floor":
		return elementwise(arg("number"), math.Floor), true
	case "Ceil":
		return elementwise(arg("number"), math.Ceil), true
	}
	return nil, false
}

// textArg is String(v ?? def).
func textArg(v Value, def string) string {
	if v == nil {
		return def
	}
	return toString(v)
}

// sum adds the elements left to right from 0, as reduce does.
func sum(items List) float64 {
	total := 0.0
	for _, v := range items {
		total += toNumber(v)
	}
	return total
}

// fold is Math.min or Math.max over a list, 0 for anything else or an empty
// list. math.Min and math.Max treat NaN and -0 as JavaScript does.
func fold(v Value, f func(x, y float64) float64) float64 {
	items, _ := v.(List)
	if len(items) == 0 {
		return 0
	}
	acc := toNumber(items[0])
	for _, item := range items {
		acc = f(acc, toNumber(item))
	}
	return acc
}

// elementwise applies f to a number, or to each element of a list, nested
// lists included.
func elementwise(v Value, f func(float64) float64) Value {
	items, ok := v.(List)
	if !ok {
		return Number(f(toNumber(v)))
	}
	out := make(List, len(items))
	for i, item := range items {
		out[i] = elementwise(item, f)
	}
	return out
}

// resolveField reads a dot path ("customer.name") from v as lang-core's
// resolveField does: a plain property read at each step, null once a step
// reads null.
func resolveField(v Value, path string) Value {
	if path == "" {
		return nil
	}
	for part := range strings.SplitSeq(path, ".") {
		if v == nil {
			return nil
		}
		v = property(v, part)
	}
	return v
}

// property is v[key] in JavaScript for the values a field path can reach:
// object keys, list indices and length, string indices and length.
// Anything else reads undefined, which is null here; that includes a
// component instance, whose member access gives null (spec §3.1).
func property(v Value, key string) Value {
	switch v := v.(type) {
	case *Map:
		got, _ := v.Get(key)
		return got
	case List:
		if key == "length" {
			return Number(len(v))
		}
		if i, ok := arrayIndex(key); ok && uint64(i) < uint64(len(v)) {
			return v[i]
		}
	case String:
		if key == "length" {
			return Number(utf16Len(string(v)))
		}
		if i, ok := arrayIndex(key); ok {
			if s, ok := utf16At(string(v), int(i)); ok {
				return String(s)
			}
		}
	}
	return nil
}

func filter(items List, field, op string, value Value) List {
	var needle string
	if op == "contains" {
		needle = textArg(value, "")
	}
	keep := func(item Value) bool {
		v := item
		if field != "" {
			v = resolveField(item, field)
		}
		switch op {
		case "==":
			return looseEqual(v, value)
		case "!=":
			return !looseEqual(v, value)
		case ">":
			return toNumber(v) > toNumber(value)
		case "<":
			return toNumber(v) < toNumber(value)
		case ">=":
			return toNumber(v) >= toNumber(value)
		case "<=":
			return toNumber(v) <= toNumber(value)
		case "contains":
			return strings.Contains(textArg(v, ""), needle)
		}
		return false
	}
	out := List{}
	for _, item := range items {
		if keep(item) {
			out = append(out, item)
		}
	}
	return out
}

// sortEntry is the sort key of a list element, worked out once.
type sortEntry struct {
	key Value
	// numeric reports a number, or a non-empty string that reads as one.
	numeric bool
	num     float64
	// text is the collation key of String(key ?? "").
	text []byte
}

// sortBy is @Sort: lang-core's comparator under V8's sort. Two numeric keys
// compare by difference; any other pair by localeCompare of their text. The
// mixed rule is not always a consistent order ("2" < "10" < "1a" < "2"), so
// jsSort reproduces V8's sort comparison by comparison.
func sortBy(items List, field string, desc bool) List {
	entries := make([]sortEntry, len(items))
	allNumeric := true
	for i, item := range items {
		e := &entries[i]
		e.key = item
		if field != "" {
			e.key = resolveField(item, field)
		}
		switch k := e.key.(type) {
		case Number:
			e.numeric, e.num = true, float64(k)
		case String:
			if n := stringToNumber(string(k)); k != "" && !math.IsNaN(n) {
				e.numeric, e.num = true, n
			}
		}
		allNumeric = allNumeric && e.numeric
	}
	// Text keys are only compared when some key is not numeric.
	if !allNumeric {
		for i := range entries {
			entries[i].text = collationKey(textArg(entries[i].key, ""))
		}
	}
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	jsSort(order, func(x, y int) bool {
		a, b := &entries[x], &entries[y]
		var d float64
		if a.numeric && b.numeric {
			d = a.num - b.num
		} else {
			d = float64(bytes.Compare(a.text, b.text))
		}
		if desc {
			d = -d
		}
		return d < 0
	})
	out := make(List, len(order))
	for i, j := range order {
		out[i] = items[j]
	}
	return out
}

// jsSort sorts a in place as V8's Array.prototype.sort does: the TimSort of
// V8's array-sort.tq, making the same comparisons in the same order. Any
// stable sort agrees with it for a consistent order; this one also agrees
// when the order is not consistent, as @Sort's can be. less(x, y) is
// SortCompare(x, y) < 0, where a NaN comparison counts as 0.
func jsSort[T any](a []T, less func(x, y T) bool) {
	if len(a) < 2 {
		return
	}
	s := &timSort[T]{a: a, less: less, minGallop: minGallopWins}
	s.sort()
}

// minGallopWins is how many wins in a row switch a merge to galloping.
const minGallopWins = 7

type sortRun struct{ base, length int }

type timSort[T any] struct {
	a         []T
	less      func(x, y T) bool
	minGallop int
	runs      []sortRun
	tmp       []T
}

func (s *timSort[T]) sort() {
	low, remaining := 0, len(s.a)
	minRun := minRunLength(remaining)
	for remaining != 0 {
		n := s.countAndMakeRun(low, low+remaining)
		if n < minRun {
			forced := min(minRun, remaining)
			s.binaryInsertionSort(low, low+n, low+forced)
			n = forced
		}
		s.runs = append(s.runs, sortRun{low, n})
		s.mergeCollapse()
		low += n
		remaining -= n
	}
	for len(s.runs) > 1 {
		n := len(s.runs) - 2
		if n > 0 && s.runs[n-1].length < s.runs[n+1].length {
			n--
		}
		s.mergeAt(n)
	}
}

// minRunLength is n itself below 64, else a length between 32 and 64 that
// splits n into a power of two runs, or a little fewer.
func minRunLength(n int) int {
	r := 0
	for n >= 64 {
		r |= n & 1
		n >>= 1
	}
	return n + r
}

// countAndMakeRun returns the length of the run starting at low: ascending,
// or strictly descending and then reversed in place.
func (s *timSort[T]) countAndMakeRun(low, high int) int {
	a := s.a
	if low+1 == high {
		return 1
	}
	n := 2
	descending := s.less(a[low+1], a[low])
	for i := low + 2; i < high; i++ {
		if s.less(a[i], a[i-1]) != descending {
			break
		}
		n++
	}
	if descending {
		slices.Reverse(a[low : low+n])
	}
	return n
}

// binaryInsertionSort extends the sorted a[low:start] to a[low:high].
func (s *timSort[T]) binaryInsertionSort(low, start, high int) {
	a := s.a
	if start == low {
		start++
	}
	for ; start < high; start++ {
		pivot := a[start]
		left, right := low, start
		for left < right {
			mid := left + (right-left)>>1
			if s.less(pivot, a[mid]) {
				right = mid
			} else {
				left = mid + 1
			}
		}
		copy(a[left+1:start+1], a[left:start])
		a[left] = pivot
	}
}

// mergeCollapse merges pending runs until their lengths shrink fast enough
// down the stack.
func (s *timSort[T]) mergeCollapse() {
	for len(s.runs) > 1 {
		n := len(s.runs) - 2
		if !s.runInvariant(n+1) || !s.runInvariant(n) {
			if s.runs[n-1].length < s.runs[n+1].length {
				n--
			}
		} else if s.runs[n].length > s.runs[n+1].length {
			return
		}
		s.mergeAt(n)
	}
}

func (s *timSort[T]) runInvariant(n int) bool {
	return n < 2 || s.runs[n-2].length > s.runs[n-1].length+s.runs[n].length
}

// mergeAt merges pending runs i and i+1.
func (s *timSort[T]) mergeAt(i int) {
	baseA, lenA := s.runs[i].base, s.runs[i].length
	baseB, lenB := s.runs[i+1].base, s.runs[i+1].length
	s.runs[i].length = lenA + lenB
	s.runs = slices.Delete(s.runs, i+1, i+2)

	// Elements of A before where B's first belongs are already in place, and
	// so are elements of B after where A's last belongs.
	k := s.gallopRight(s.a, s.a[baseB], baseA, lenA, 0)
	baseA += k
	lenA -= k
	if lenA == 0 {
		return
	}
	lenB = s.gallopLeft(s.a, s.a[baseA+lenA-1], baseB, lenB, lenB-1)
	if lenB == 0 {
		return
	}
	if lenA <= lenB {
		s.mergeLow(baseA, lenA, baseB, lenB)
	} else {
		s.mergeHigh(baseA, lenA, baseB, lenB)
	}
}

// gallopLeft returns where key goes in the sorted arr[base:base+length],
// left of any equal elements, searching out from hint.
func (s *timSort[T]) gallopLeft(arr []T, key T, base, length, hint int) int {
	lastOfs, ofs := 0, 1
	if s.less(arr[base+hint], key) {
		// arr[hint] < key: gallop right.
		maxOfs := length - hint
		for ofs < maxOfs && s.less(arr[base+hint+ofs], key) {
			lastOfs, ofs = ofs, ofs<<1+1
		}
		ofs = min(ofs, maxOfs)
		lastOfs, ofs = lastOfs+hint, ofs+hint
	} else {
		// key <= arr[hint]: gallop left.
		maxOfs := hint + 1
		for ofs < maxOfs && !s.less(arr[base+hint-ofs], key) {
			lastOfs, ofs = ofs, ofs<<1+1
		}
		ofs = min(ofs, maxOfs)
		lastOfs, ofs = hint-ofs, hint-lastOfs
	}
	// arr[lastOfs] < key <= arr[ofs]: binary search between them.
	lastOfs++
	for lastOfs < ofs {
		m := lastOfs + (ofs-lastOfs)>>1
		if s.less(arr[base+m], key) {
			lastOfs = m + 1
		} else {
			ofs = m
		}
	}
	return ofs
}

// gallopRight returns where key goes in the sorted arr[base:base+length],
// right of any equal elements, searching out from hint.
func (s *timSort[T]) gallopRight(arr []T, key T, base, length, hint int) int {
	lastOfs, ofs := 0, 1
	if s.less(key, arr[base+hint]) {
		// key < arr[hint]: gallop left.
		maxOfs := hint + 1
		for ofs < maxOfs && s.less(key, arr[base+hint-ofs]) {
			lastOfs, ofs = ofs, ofs<<1+1
		}
		ofs = min(ofs, maxOfs)
		lastOfs, ofs = hint-ofs, hint-lastOfs
	} else {
		// arr[hint] <= key: gallop right.
		maxOfs := length - hint
		for ofs < maxOfs && !s.less(key, arr[base+hint+ofs]) {
			lastOfs, ofs = ofs, ofs<<1+1
		}
		ofs = min(ofs, maxOfs)
		lastOfs, ofs = lastOfs+hint, ofs+hint
	}
	// arr[lastOfs] <= key < arr[ofs]: binary search between them.
	lastOfs++
	for lastOfs < ofs {
		m := lastOfs + (ofs-lastOfs)>>1
		if s.less(key, arr[base+m]) {
			ofs = m
		} else {
			lastOfs = m + 1
		}
	}
	return ofs
}

// mergeLow merges the adjacent runs A and B, A the shorter, front to back
// through a copy of A.
func (s *timSort[T]) mergeLow(baseA, lenA, baseB, lenB int) {
	a := s.a
	s.tmp = append(s.tmp[:0], a[baseA:baseA+lenA]...)
	tmp := s.tmp
	dest, ct, cb := baseA, 0, baseB
	minGallop := s.minGallop
	var winsA, winsB int

	a[dest] = a[cb]
	dest++
	cb++
	lenB--
	if lenB == 0 {
		goto succeed
	}
	if lenA == 1 {
		goto copyB
	}
	for {
		winsA, winsB = 0, 0
		// Take one element at a time until one run keeps winning.
		for {
			if s.less(a[cb], tmp[ct]) {
				a[dest] = a[cb]
				dest++
				cb++
				winsB++
				lenB--
				winsA = 0
				if lenB == 0 {
					goto succeed
				}
				if winsB >= minGallop {
					break
				}
			} else {
				a[dest] = tmp[ct]
				dest++
				ct++
				winsA++
				lenA--
				winsB = 0
				if lenA == 1 {
					goto copyB
				}
				if winsA >= minGallop {
					break
				}
			}
		}
		// Gallop while either run keeps winning by long stretches.
		minGallop++
		for first := true; first || winsA >= minGallopWins || winsB >= minGallopWins; first = false {
			minGallop = max(1, minGallop-1)
			s.minGallop = minGallop
			winsA = s.gallopRight(tmp, a[cb], ct, lenA, 0)
			if winsA > 0 {
				copy(a[dest:], tmp[ct:ct+winsA])
				dest += winsA
				ct += winsA
				lenA -= winsA
				if lenA == 1 {
					goto copyB
				}
				// Only an inconsistent order empties A here.
				if lenA == 0 {
					goto succeed
				}
			}
			a[dest] = a[cb]
			dest++
			cb++
			lenB--
			if lenB == 0 {
				goto succeed
			}
			winsB = s.gallopLeft(a, tmp[ct], cb, lenB, 0)
			if winsB > 0 {
				copy(a[dest:], a[cb:cb+winsB])
				dest += winsB
				cb += winsB
				lenB -= winsB
				if lenB == 0 {
					goto succeed
				}
			}
			a[dest] = tmp[ct]
			dest++
			ct++
			lenA--
			if lenA == 1 {
				goto copyB
			}
		}
		minGallop++ // Leaving galloping mode costs.
		s.minGallop = minGallop
	}
succeed:
	if lenA > 0 {
		copy(a[dest:], tmp[ct:ct+lenA])
	}
	return
copyB:
	// The last element of A belongs after the rest of B.
	copy(a[dest:], a[cb:cb+lenB])
	a[dest+lenB] = tmp[ct]
}

// mergeHigh merges the adjacent runs A and B, B the shorter, back to front
// through a copy of B.
func (s *timSort[T]) mergeHigh(baseA, lenA, baseB, lenB int) {
	a := s.a
	s.tmp = append(s.tmp[:0], a[baseB:baseB+lenB]...)
	tmp := s.tmp
	dest, ct, ca := baseB+lenB-1, lenB-1, baseA+lenA-1
	minGallop := s.minGallop
	var winsA, winsB, k int

	a[dest] = a[ca]
	dest--
	ca--
	lenA--
	if lenA == 0 {
		goto succeed
	}
	if lenB == 1 {
		goto copyA
	}
	for {
		winsA, winsB = 0, 0
		// Take one element at a time until one run keeps winning.
		for {
			if s.less(tmp[ct], a[ca]) {
				a[dest] = a[ca]
				dest--
				ca--
				winsA++
				lenA--
				winsB = 0
				if lenA == 0 {
					goto succeed
				}
				if winsA >= minGallop {
					break
				}
			} else {
				a[dest] = tmp[ct]
				dest--
				ct--
				winsB++
				lenB--
				winsA = 0
				if lenB == 1 {
					goto copyA
				}
				if winsB >= minGallop {
					break
				}
			}
		}
		// Gallop while either run keeps winning by long stretches.
		minGallop++
		for first := true; first || winsA >= minGallopWins || winsB >= minGallopWins; first = false {
			minGallop = max(1, minGallop-1)
			s.minGallop = minGallop
			k = s.gallopRight(a, tmp[ct], baseA, lenA, lenA-1)
			winsA = lenA - k
			if winsA > 0 {
				dest -= winsA
				ca -= winsA
				copy(a[dest+1:], a[ca+1:ca+1+winsA])
				lenA -= winsA
				if lenA == 0 {
					goto succeed
				}
			}
			a[dest] = tmp[ct]
			dest--
			ct--
			lenB--
			if lenB == 1 {
				goto copyA
			}
			k = s.gallopLeft(tmp, a[ca], 0, lenB, lenB-1)
			winsB = lenB - k
			if winsB > 0 {
				dest -= winsB
				ct -= winsB
				copy(a[dest+1:], tmp[ct+1:ct+1+winsB])
				lenB -= winsB
				if lenB == 1 {
					goto copyA
				}
				// Only an inconsistent order empties B here.
				if lenB == 0 {
					goto succeed
				}
			}
			a[dest] = a[ca]
			dest--
			ca--
			lenA--
			if lenA == 0 {
				goto succeed
			}
		}
		minGallop++ // Leaving galloping mode costs.
		s.minGallop = minGallop
	}
succeed:
	if lenB > 0 {
		copy(a[dest-(lenB-1):], tmp[:lenB])
	}
	return
copyA:
	// The first element of B belongs before the rest of A.
	dest -= lenA
	ca -= lenA
	copy(a[dest+1:], a[ca+1:ca+1+lenA])
	a[dest] = tmp[ct]
}

// collate compares two texts as String.prototype.localeCompare does with no
// arguments in V8, which uses ICU's root collation (CLDR root, the Unicode
// Collation Algorithm at tertiary strength): -1, 0 or 1.
//
// Scope: the result matches V8 for text made of ASCII; the letters, digits,
// punctuation and symbols of Latin-1; Latin Extended-A; precomposed Latin
// letters with canonical decompositions (Latin Extended-B and Additional,
// such as Vietnamese ậ and Romanian ș); combining diacritics U+0300–U+0362;
// the General Punctuation block up to U+205F; every Unicode space; and the
// characters collation ignores (controls, format characters, variation
// selectors). That covers case (a < A), accents (e < é < ê), special letters
// (æ, ß, ø, ð, þ, ĳ, the Catalan l·l) and canonical equivalence (é equals
// e + U+0301). Outside it the order is approximate: other punctuation,
// symbols and currency signs sort after the listed ones of their kind,
// decimal digits of other scripts as their value, and other letters after
// Latin by lowercase code point, uppercase after lowercase.
func collate(a, b string) int {
	if a == b {
		return 0
	}
	return bytes.Compare(collationKey(a), collationKey(b))
}

// collationElement holds the weights of one collation element: the base
// character (primary), its accent (secondary) and its case or variant
// (tertiary). A combining mark has no primary weight: it only adds an accent
// to the element before it.
type collationElement struct {
	primary   uint32
	secondary uint8
	tertiary  uint8
}

// Primary weights: a group in the top bits, then the position in the
// group's list, or unlisted plus the code point for characters outside the
// lists. Groups sort as the root collation orders them.
const (
	groupPunct    = 1 << 21 // whitespace, then punctuation
	groupSymbol   = 2 << 21
	groupCurrency = 3 << 21
	groupLetter   = 4 << 21 // digits, then letters
	unlisted      = 0x100
)

// Secondary weights. Variants of a base character (‘ of ', ð of d) weigh
// just above secCommon and below every accent.
const (
	secCommon    = 0x05
	secVariant   = 0x06
	secMark      = 0x20 // the first accent weight, see markOrder
	secOtherMark = 0x7f
)

// Tertiary weights, in the order of the Unicode Collation Algorithm's.
const (
	terLower       = 0x02
	terWide        = 0x03
	terCompat      = 0x04
	terUpper       = 0x08
	terCompatUpper = 0x0a
	terSuper       = 0x14
	terNoBreak     = 0x1b
)

// The characters with their own primary weight, in root collation order.
const (
	punctOrder    = "\t\n\v\f\r\u0085\u2028\u2029 ‾_‗-‐‒–—―⁓,;⁏:!¡?¿‽.·⁕⁖⁘⁙⁚⁛⁜⁝⁞'‹›\"«»()[]{}⁅⁆‖§¶⁋@*⁎⁑/\\&⁊#%‰‱†‡•‣‧⁃⁌⁍′‵‸※‿⁔⁀⁐⁁⁂"
	symbolOrder   = "`´^¯¨¸°©®+±÷×<=>¬|¦~⁒⁄"
	currencyOrder = "¤¢$£¥€"
	letterOrder   = "0123456789abcdefghiıjklmnŋopqĸrstŧuvwxyzþʼ"
)

// markOrder lists the combining diacritics by accent weight, lightest first.
// Marks in one string weigh the same.
var markOrder = []string{
	"\u0332", "\u0313", "\u0314", "\u0301", "\u0300", "\u0306", "\u0302", "\u030c", "\u030a", "\u0342",
	"\u0308", "\u030b", "\u0303", "\u0307", "\u0338", "\u0327", "\u0328", "\u0304",
	"\u030d\u030e\u0312\u0315\u031a\u033d\u033e\u033f\u0346\u034a\u034b\u034c\u0350\u0351\u0352\u0357\u035b\u035d\u035e",
	"\u0316\u0317\u0318\u0319\u031c\u031d\u031e\u031f\u0320\u0329\u032a\u032b\u032c\u032f\u0333\u033a\u033b\u033c" +
		"\u0347\u0348\u0349\u034d\u034e\u0353\u0354\u0355\u0356\u0359\u035a\u035c\u035f\u0362",
	"\u0336\u0337", "\u0335", "\u0305", "\u0309", "\u030f", "\u0310", "\u0311", "\u031b", "\u0321", "\u0322",
	"\u0323", "\u0324", "\u0325", "\u0326", "\u032d", "\u032e", "\u0330", "\u0331", "\u0334", "\u0339",
	"\u0345", "\u0358", "\u0360", "\u0361",
}

// collationVariants are characters that sort as other characters (as) with
// a different accent or case: the first element of as takes secondary (0
// keeps it), and every element with a primary weight takes tertiary.
var collationVariants = []struct {
	r         rune
	as        string
	secondary uint8
	tertiary  uint8
}{
	{'\u3000', " ", 0, terWide},
	{'\u1680', " ", 0, terCompat},
	{'\u2000', " ", 0, terCompat},
	{'\u2001', " ", 0, terCompat},
	{'\u2002', " ", 0, terCompat},
	{'\u2003', " ", 0, terCompat},
	{'\u2004', " ", 0, terCompat},
	{'\u2005', " ", 0, terCompat},
	{'\u2006', " ", 0, terCompat},
	{'\u2008', " ", 0, terCompat},
	{'\u2009', " ", 0, terCompat},
	{'\u200a', " ", 0, terCompat},
	{'\u205f', " ", 0, terCompat},
	{'\u00a0', " ", 0, terNoBreak},
	{'\u2007', " ", 0, terNoBreak},
	{'\u202f', " ", 0, terNoBreak},
	{'‑', "‐", 0, terNoBreak},
	{'․', ".", 0, terCompat},
	{'‥', "..", 0, terCompat},
	{'…', "...", 0, terCompat},
	{'‼', "!!", 0, terCompat},
	{'⁉', "!?", 0, terCompat},
	{'⁈', "?!", 0, terCompat},
	{'⁇', "??", 0, terCompat},
	{'‘', "'", secVariant, terLower},
	{'’', "'", secVariant + 1, terLower},
	{'‚', "'", secVariant + 2, terLower},
	{'‛', "'", secVariant + 3, terLower},
	{'“', "\"", secVariant, terLower},
	{'”', "\"", secVariant + 1, terLower},
	{'„', "\"", secVariant + 2, terLower},
	{'‟', "\"", secVariant + 3, terLower},
	{'″', "′′", 0, terCompat},
	{'‴', "′′′", 0, terCompat},
	{'⁗', "′′′′", 0, terCompat},
	{'‶', "‵‵", 0, terCompat},
	{'‷', "‵‵‵", 0, terCompat},
	{'¹', "1", 0, terSuper},
	{'²', "2", 0, terSuper},
	{'³', "3", 0, terSuper},
	{'¼', "1⁄4", 0, terCompat},
	{'½', "1⁄2", 0, terCompat},
	{'¾', "3⁄4", 0, terCompat},
	{'ª', "a", 0, terSuper},
	{'º', "o", 0, terSuper},
	{'µ', "μ", 0, terCompat},
	{'æ', "ae", secVariant, terCompat},
	{'Æ', "ae", secVariant, terCompatUpper},
	{'œ', "oe", secVariant, terCompat},
	{'Œ', "oe", secVariant, terCompatUpper},
	{'ß', "ss", secVariant, terCompat},
	{'ẞ', "ss", secVariant, terCompatUpper},
	{'ð', "d", secVariant, terLower},
	{'Ð', "d", secVariant, terUpper},
	{'ŀ', "l", secVariant, terLower},
	{'Ŀ', "l", secVariant, terUpper},
	{'ſ', "s", secVariant, terCompat},
	{'ĳ', "ij", 0, terCompat},
	{'Ĳ', "ij", 0, terCompatUpper},
	{'ŉ', "ʼn", 0, terCompat},
	{'ø', "o\u0338", 0, terLower},
	{'Ø', "o\u0338", 0, terUpper},
	{'đ', "d\u0335", 0, terLower},
	{'Đ', "d\u0335", 0, terUpper},
	{'ħ', "h\u0335", 0, terLower},
	{'Ħ', "h\u0335", 0, terUpper},
	{'ł', "l\u0335", 0, terLower},
	{'Ł', "l\u0335", 0, terUpper},
}

// latinDecompositions are the canonical decompositions (NFD) of the
// precomposed Latin letters: composed[i] is bases[i] plus mark. A base may
// itself decompose (ậ is ạ plus U+0302).
var latinDecompositions = []struct {
	mark            rune
	bases, composed string
}{
	{0x300, "AEIOUaeiouÜüNnĒēŌōWwÂâĂăÊêÔôƠơƯưYy", "ÀÈÌÒÙàèìòùǛǜǸǹḔḕṐṑẀẁẦầẰằỀềỒồỜờỪừỲỳ"},
	{0x301, "AEIOUYaeiouyCcLlNnRrSsZzÜüGgÅåÆæØøÇçĒēÏïKkMmÕõŌōPpŨũWwÂâĂăÊêÔôƠơƯư", "ÁÉÍÓÚÝáéíóúýĆćĹĺŃńŔŕŚśŹźǗǘǴǵǺǻǼǽǾǿḈḉḖḗḮḯḰḱḾḿṌṍṒṓṔṕṸṹẂẃẤấẮắẾếỐốỚớỨứ"},
	{0x302, "AEIOUaeiouCcGgHhJjSsWwYyZzẠạẸẹỌọ", "ÂÊÎÔÛâêîôûĈĉĜĝĤĥĴĵŜŝŴŵŶŷẐẑẬậỆệỘộ"},
	{0x303, "ANOanoIiUuVvÂâĂăEeÊêÔôƠơƯưYy", "ÃÑÕãñõĨĩŨũṼṽẪẫẴẵẼẽỄễỖỗỠỡỮữỸỹ"},
	{0x304, "AaEeIiOoUuÜüÄäȦȧÆæǪǫÖöÕõȮȯYyGgḶḷṚṛ", "ĀāĒēĪīŌōŪūǕǖǞǟǠǡǢǣǬǭȪȫȬȭȰȱȲȳḠḡḸḹṜṝ"},
	{0x306, "AaEeGgIiOoUuȨȩẠạ", "ĂăĔĕĞğĬĭŎŏŬŭḜḝẶặ"},
	{0x307, "CcEeGgIZzAaOoBbDdFfHhMmNnPpRrSsŚśŠšṢṣTtWwXxYyſ", "ĊċĖėĠġİŻżȦȧȮȯḂḃḊḋḞḟḢḣṀṁṄṅṖṗṘṙṠṡṤṥṦṧṨṩṪṫẆẇẊẋẎẏẛ"},
	{0x308, "AEIOUaeiouyYHhÕõŪūWwXxt", "ÄËÏÖÜäëïöüÿŸḦḧṎṏṺṻẄẅẌẍẗ"},
	{0x309, "AaÂâĂăEeÊêIiOoÔôƠơUuƯưYy", "ẢảẨẩẲẳẺẻỂểỈỉỎỏỔổỞởỦủỬửỶỷ"},
	{0x30a, "AaUuwy", "ÅåŮůẘẙ"},
	{0x30b, "OoUu", "ŐőŰű"},
	{0x30c, "CcDdEeLlNnRrSsTtZzAaIiOoUuÜüGgKkƷʒjHh", "ČčĎďĚěĽľŇňŘřŠšŤťŽžǍǎǏǐǑǒǓǔǙǚǦǧǨǩǮǯǰȞȟ"},
	{0x30f, "AaEeIiOoRrUu", "ȀȁȄȅȈȉȌȍȐȑȔȕ"},
	{0x311, "AaEeIiOoRrUu", "ȂȃȆȇȊȋȎȏȒȓȖȗ"},
	{0x31b, "OoUu", "ƠơƯư"},
	{0x323, "BbDdHhKkLlMmNnRrSsTtVvWwZzAaEeIiOoƠơUuƯưYy", "ḄḅḌḍḤḥḲḳḶḷṂṃṆṇṚṛṢṣṬṭṾṿẈẉẒẓẠạẸẹỊịỌọỢợỤụỰựỴỵ"},
	{0x324, "Uu", "Ṳṳ"},
	{0x325, "Aa", "Ḁḁ"},
	{0x326, "SsTt", "ȘșȚț"},
	{0x327, "CcGgKkLlNnRrSsTtEeDdHh", "ÇçĢģĶķĻļŅņŖŗŞşŢţȨȩḐḑḨḩ"},
	{0x328, "AaEeIiUuOo", "ĄąĘęĮįŲųǪǫ"},
	{0x32d, "DdEeLlNnTtUu", "ḒḓḘḙḼḽṊṋṰṱṶṷ"},
	{0x32e, "Hh", "Ḫḫ"},
	{0x330, "EeIiUu", "ḚḛḬḭṴṵ"},
	{0x331, "BbDdKkLlNnRrTtZzh", "ḆḇḎḏḴḵḺḻṈṉṞṟṮṯẔẕẖ"},
}

// decomposition is one step of a canonical decomposition.
type decomposition struct{ base, mark rune }

var (
	decompositions    = buildDecompositions()
	collationElements = buildCollationElements()
)

func buildDecompositions() map[rune]decomposition {
	m := make(map[rune]decomposition)
	for _, d := range latinDecompositions {
		bases := []rune(d.bases)
		for i, r := range []rune(d.composed) {
			m[r] = decomposition{bases[i], d.mark}
		}
	}
	return m
}

// buildCollationElements maps each listed character, its uppercase, each
// accent and each variant to its collation elements.
func buildCollationElements() map[rune][]collationElement {
	m := make(map[rune][]collationElement)
	list := func(group uint32, order string) {
		i := uint32(0)
		for _, r := range order {
			m[r] = []collationElement{{group + i, secCommon, terLower}}
			i++
		}
	}
	list(groupPunct, punctOrder)
	list(groupSymbol, symbolOrder)
	list(groupCurrency, currencyOrder)
	list(groupLetter, letterOrder)
	for _, r := range letterOrder {
		// Skip ı, whose uppercase is I, already the uppercase of i.
		if u := unicode.ToUpper(r); u != r && m[u] == nil {
			m[u] = []collationElement{{m[r][0].primary, secCommon, terUpper}}
		}
	}
	for i, marks := range markOrder {
		for _, r := range marks {
			m[r] = []collationElement{{0, secMark + uint8(i), terLower}}
		}
	}
	for _, v := range collationVariants {
		var es []collationElement
		for _, r := range v.as {
			es = appendElement(es, m, r)
		}
		if v.secondary != 0 {
			es[0].secondary = v.secondary
		}
		for i := range es {
			if es[i].primary != 0 {
				es[i].tertiary = v.tertiary
			}
		}
		m[v.r] = es
	}
	return m
}

// appendElement appends the collation elements of the decomposed character
// r, looked up in table.
func appendElement(dst []collationElement, table map[rune][]collationElement, r rune) []collationElement {
	if es, ok := table[r]; ok {
		return append(dst, es...)
	}
	switch {
	case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Variation_Selector) || r == '\u034f':
		return dst
	case unicode.In(r, unicode.Mn, unicode.Me):
		return append(dst, collationElement{0, secOtherMark, terLower})
	case unicode.IsDigit(r):
		return append(dst, collationElement{groupLetter + digitOf(r), secCommon, terLower})
	case unicode.IsPunct(r):
		return append(dst, collationElement{groupPunct + unlisted + uint32(r), secCommon, terLower})
	case unicode.Is(unicode.Sc, r):
		return append(dst, collationElement{groupCurrency + unlisted + uint32(r), secCommon, terLower})
	case unicode.IsSymbol(r):
		return append(dst, collationElement{groupSymbol + unlisted + uint32(r), secCommon, terLower})
	}
	lower, ter := unicode.ToLower(r), uint8(terLower)
	if lower != r {
		ter = terUpper
	}
	return append(dst, collationElement{groupLetter + unlisted + uint32(lower), secCommon, ter})
}

// digitOf is the value of decimal digit r. Unicode puts every script's
// digits in runs of ten from zero, so the value is the distance from the
// run's start.
func digitOf(r rune) uint32 {
	start := r
	for unicode.IsDigit(start - 1) {
		start--
	}
	return uint32(r-start) % 10
}

// combiningClass is the canonical combining class of the diacritics in
// U+0300–U+036F, which canonical ordering sorts marks by; 0 for others.
func combiningClass(r rune) uint8 {
	switch {
	case r < 0x300 || r > 0x36f || r == 0x34f:
		return 0
	case r >= 0x334 && r <= 0x338:
		return 1
	case r == 0x31b:
		return 216
	case r == 0x321 || r == 0x322 || r == 0x327 || r == 0x328:
		return 202
	case r == 0x345:
		return 240
	case r == 0x315 || r == 0x31a || r == 0x358:
		return 232
	case r == 0x35c || r == 0x35f || r == 0x362:
		return 233
	case r == 0x35d || r == 0x35e || r == 0x360 || r == 0x361:
		return 234
	case r >= 0x316 && r <= 0x333, r >= 0x339 && r <= 0x33c, r >= 0x347 && r <= 0x349,
		r == 0x34d || r == 0x34e, r >= 0x353 && r <= 0x356, r == 0x359 || r == 0x35a:
		return 220
	}
	return 230
}

// appendNFD appends the canonical decomposition of r.
func appendNFD(dst []rune, r rune) []rune {
	if d, ok := decompositions[r]; ok {
		return append(appendNFD(dst, d.base), d.mark)
	}
	switch r {
	case '\u0340':
		r = '\u0300'
	case '\u0341':
		r = '\u0301'
	case '\u0343':
		r = '\u0313'
	case '\u0344':
		return append(dst, '\u0308', '\u0301')
	}
	return append(dst, r)
}

// collationKey is the sort key of s: its primary weights, then its
// secondary, then its tertiary, each level ended by a zero byte. Keys
// compare bytewise as the texts collate.
func collationKey(s string) []byte {
	var runeBuf [64]rune
	rs := runeBuf[:0]
	for _, r := range s {
		rs = appendNFD(rs, r)
	}
	// Canonical ordering: marks after a base sort stably by class.
	for i := 1; i < len(rs); i++ {
		c := combiningClass(rs[i])
		for j := i; c != 0 && j > 0 && combiningClass(rs[j-1]) > c; j-- {
			rs[j-1], rs[j] = rs[j], rs[j-1]
		}
	}

	var elemBuf [64]collationElement
	es := elemBuf[:0]
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		// The root collation's one Latin contraction: l· (Catalan l·l) sorts
		// as ŀ.
		if (r == 'l' || r == 'L') && i+1 < len(rs) && rs[i+1] == '·' {
			e := collationElements[r][0]
			e.secondary = secVariant
			es = append(es, e)
			i++
			continue
		}
		es = appendElement(es, collationElements, r)
	}

	key := make([]byte, 0, 5*len(es)+2)
	for _, e := range es {
		if e.primary != 0 {
			key = append(key, byte(e.primary>>16), byte(e.primary>>8), byte(e.primary))
		}
	}
	key = append(key, 0)
	for _, e := range es {
		key = append(key, e.secondary)
	}
	key = append(key, 0)
	for _, e := range es {
		key = append(key, e.tertiary)
	}
	return key
}
