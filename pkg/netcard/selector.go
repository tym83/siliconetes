package netcard

// Matches reports whether the label set satisfies the selector (Kubernetes LabelSelector
// semantics: an empty selector matches everything).
func (s Selector) Matches(l map[string]string) bool {
	for k, v := range s.MatchLabels {
		if lv, ok := l[k]; !ok || lv != v {
			return false
		}
	}
	for _, r := range s.MatchExpressions {
		lv, ok := l[r.Key]
		in := false
		for _, v := range r.Values {
			if ok && lv == v {
				in = true
			}
		}
		switch r.Operator {
		case "In":
			if !in {
				return false
			}
		case "NotIn":
			if in {
				return false
			}
		case "Exists":
			if !ok {
				return false
			}
		case "DoesNotExist":
			if ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}
