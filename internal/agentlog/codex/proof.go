package codex

import (
	"regexp"
	"strings"
)

// The functions here read programs without the texts in them. What they do not understand
// proves nothing: a call without a result is better than one with a wrong result.

var (
	functions = regexp.MustCompile(`=>|\bfunction\b|\b([\w$]+)\s*\([^()]*\)\s*\{`)
	// blocks look like the start of a method and are none.
	blocks = setOf("if", "switch", "catch", "with", "for", "while", "function")

	awaited = regexp.MustCompile(`\bawait\s*$`)
	// catches can end a program without an error after the call had one.
	catches = regexp.MustCompile(`\b(?:catch|finally|allSettled)\b|\.\s*then\s*\(`)
	throws  = regexp.MustCompile(`\b(?:throw|reject)\b`)
	// branch can leave out what comes after it.
	branch = regexp.MustCompile(`\b(?:if|else|switch|return|exit)\b|\?|&&|\|\|`)
)

const (
	// maxPlaces bounds how many functions, or uses of a variable, the reader looks at. A program
	// with more proves nothing.
	maxPlaces = 100
	// nearby is how much before a place the reader needs to see what the place is.
	nearby = 200
)

func endOf(code string) string { return code[max(0, len(code)-nearby):] }

// inFunction reports whether the call is in a function, which can run any number of times.
func inFunction(code string, call int) bool {
	before := code[:call]
	found := functions.FindAllStringSubmatchIndex(before, maxPlaces)
	if len(found) == maxPlaces {
		return true
	}
	for _, at := range found {
		from, block := at[1], true
		switch {
		case at[2] >= 0:
			if blocks[before[at[2]:at[3]]] {
				continue
			}
			from-- // The brace is a part of the match.
		case before[at[0]] == '=':
			block = strings.HasPrefix(strings.TrimLeft(before[from:], " \t\r\n"), "{")
		}
		// The braces in the text of a template do not count, and those are still there.
		if strings.Contains(before, "`") || encloses(before[from:], block) {
			return true
		}
	}
	return false
}

// encloses reports whether a function that starts with this code goes on after it. block is
// true for one whose body is in braces.
func encloses(code string, block bool) bool {
	depth := 0
	for i := range len(code) {
		switch code[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
			if depth < 0 || depth == 0 && block && code[i] == '}' {
				return false
			}
		case ';', ',':
			if depth == 0 && !block {
				return false
			}
		}
	}
	return true
}

// callEnd returns the offset after the call whose arguments start at the offset from.
func callEnd(code string, from int, texts []text) int {
	depth := 1
	for i := from; i < len(code); i++ {
		for len(texts) > 0 && texts[0].start <= i {
			if texts[0].start == i {
				i = texts[0].end
			}
			texts = texts[1:]
		}
		if i >= len(code) {
			break
		}
		switch code[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
		}
		if depth == 0 {
			return i + 1
		}
	}
	return len(code)
}

// proofOf says what the end of a program proves about its call, which is from start to end.
func proofOf(code string, start, end int) proof {
	before, after := code[:start], code[end:]
	otherPath := branch.MatchString(code) || catches.MatchString(code)
	return proof{
		Prints:  prints(before, after) && (!otherPath || len(printing.FindAllStringIndex(code, 2)) == 1),
		Returns: awaited.MatchString(endOf(before)) && !catches.MatchString(code) && !branch.MatchString(before),
		Fails:   !throws.MatchString(code),
	}
}

var (
	printing = regexp.MustCompile(`(?:^|[^\w$.])text\s*\(`)
	// printStart and printEnd are around a value that is printed whole.
	printStart = regexp.MustCompile(`(?:^|[^\w$.])text\s*\(\s*(JSON\s*\.\s*stringify\s*\(\s*)?$`)
	printEnd   = regexp.MustCompile(`^\s*\)`)
	stringEnd  = regexp.MustCompile(`^\s*(?:,\s*(?:null|undefined)\s*(?:,\s*\d*\s*)?)?\)\s*\)`)

	assigned = regexp.MustCompile(`(?:^|[^\w$.])((?:(?:const|let|var)\s+)?([A-Za-z_$][\w$]*)\s*=\s*await\s*)$`)
	// statementEnd is what comes after a value that no operator changes.
	statementEnd = regexp.MustCompile(`^\s*(?:[;}]|$)|^[ \t\r]*\n\s*[\w$]`)
	declared     = regexp.MustCompile(`^\s*(?:let|var)\s+[\w$]+\s*;?\s*$`)

	// access reads a part of a value.
	access     = regexp.MustCompile(`^(?:\s*\??\.\s*[A-Za-z_$][\w$]*|\s*(?:\?\.)?\[[^\[\]]*\])+`)
	changes    = regexp.MustCompile(`^\s*(?:=[^=]|\+\+|--|[-+*/%&|^?<>]{1,3}=)`)
	compares   = regexp.MustCompile(`^\s*[<>]=`)
	mutates    = regexp.MustCompile(`(?:push|pop|shift|unshift|splice|sort|reverse|fill|copyWithin)$`)
	changing   = regexp.MustCompile(`(?:\+\+|--|\bdelete)\s*$`)
	takenApart = regexp.MustCompile(`\}\s*=\s*$`)
)

// isPrinted reports whether the value between these two parts of a program is printed whole.
func isPrinted(before, after string) bool {
	start := printStart.FindStringSubmatch(endOf(before))
	if start == nil {
		return false
	}
	if start[1] != "" {
		return stringEnd.MatchString(after)
	}
	return printEnd.MatchString(after)
}

// prints reports whether the program prints the value of the call between these two parts: at
// once, or from a variable that nothing changes.
func prints(before, after string) bool {
	near := endOf(before)
	if waits := awaited.FindStringIndex(near); len(waits) > 0 && isPrinted(near[:waits[0]], after) {
		return true
	}
	variable := assigned.FindStringSubmatchIndex(near)
	if variable == nil || !statementEnd.MatchString(after) {
		return false
	}
	name, earlier := near[variable[4]:variable[5]], before[:len(before)-len(near)+variable[2]]
	usedBefore, usedAfter := usesOf(name, earlier), usesOf(name, after)
	if len(usedBefore)+len(usedAfter) > maxPlaces {
		return false
	}
	for _, at := range usedBefore {
		line := earlier[strings.LastIndexAny(earlier[:at], ";\n")+1:]
		if line, _, _ = strings.Cut(line, "\n"); !declared.MatchString(strings.SplitAfter(line, ";")[0]) {
			return false // It can be another variable with the same name.
		}
	}
	printed := false
	for _, at := range usedAfter {
		from, rest := after[:at], after[at+len(name):]
		switch part := access.FindString(rest); {
		case isPrinted(from, rest):
			printed = true
		case part != "":
			rest = rest[len(part):]
			if changes.MatchString(rest) && !compares.MatchString(rest) || mutates.MatchString(part) || changing.MatchString(endOf(from)) {
				return false
			}
		case takenApart.MatchString(endOf(from)) && statementEnd.MatchString(rest):
		default:
			return false
		}
	}
	return printed
}

// usesOf returns where the variable is in the code.
func usesOf(name, code string) (uses []int) {
	isName := func(i int) bool {
		return i >= 0 && i < len(code) && (code[i] == '$' || code[i] == '_' || code[i] >= '0' && code[i] <= '9' || code[i]|0x20 >= 'a' && code[i]|0x20 <= 'z')
	}
	for from := 0; ; {
		i := strings.Index(code[from:], name)
		if i < 0 {
			return uses
		}
		i += from
		from = i + len(name)
		if !isName(i-1) && !isName(from) && (i == 0 || code[i-1] != '.') {
			uses = append(uses, i)
		}
	}
}
