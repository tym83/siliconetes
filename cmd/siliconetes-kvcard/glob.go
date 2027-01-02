package main

// globMatch is Valkey's stringmatchlen (src/util.c:67-196, tag 9.2.2): '*',
// '?', '[...]' with ranges, '^' negation and '\' escapes, case sensitive.
func globMatch(pattern, s []byte) bool {
	skip := false
	return globImpl(pattern, s, &skip, 0)
}

func globImpl(p, s []byte, skipLonger *bool, nesting int) bool {
	if nesting > 1000 {
		return false
	}
	for len(p) > 0 && len(s) > 0 {
		switch p[0] {
		case '*':
			for len(p) > 1 && p[1] == '*' {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for len(s) > 0 {
				if globImpl(p[1:], s, skipLonger, nesting+1) {
					return true
				}
				if *skipLonger {
					return false
				}
				s = s[1:]
			}
			*skipLonger = true
			return false
		case '?':
			s = s[1:]
		case '[':
			p = p[1:]
			not := len(p) > 0 && p[0] == '^'
			if not {
				p = p[1:]
			}
			match := false
			// i walks the class; p keeps pointing at its start until the end
			i := 0
			for {
				rest := len(p) - i
				if rest >= 2 && p[i] == '\\' {
					i++
					if p[i] == s[0] {
						match = true
					}
				} else if rest == 0 { // unterminated class: the pattern ends here
					i = len(p)
					break
				} else if p[i] == ']' {
					break
				} else if rest >= 3 && p[i+1] == '-' {
					start, end, c := p[i], p[i+2], s[0]
					if start > end {
						start, end = end, start
					}
					i += 2
					if c >= start && c <= end {
						match = true
					}
				} else if p[i] == s[0] {
					match = true
				}
				i++
			}
			if i > len(p) {
				i = len(p)
			}
			p = p[i:]
			if not {
				match = !match
			}
			if !match {
				return false
			}
			s = s[1:]
		case '\\':
			if len(p) >= 2 {
				p = p[1:]
			}
			fallthrough
		default:
			if p[0] != s[0] {
				return false
			}
			s = s[1:]
		}
		if len(p) > 0 {
			p = p[1:]
		}
		if len(s) == 0 {
			for len(p) > 0 && p[0] == '*' {
				p = p[1:]
			}
			break
		}
	}
	return len(p) == 0 && len(s) == 0
}
