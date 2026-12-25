package server

import "strings"

// csvSafeCell neutralises spreadsheet formula injection: cells starting with
// =, +, -, @, tab or carriage return get a leading apostrophe so Excel/WPS
// treat them as text. Applied to every exported cell (guestbook, download
// stats) before handing values to encoding/csv.
func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	if strings.TrimLeft(s, " ") != "" {
		// Also guard formulas hidden behind leading spaces (Excel trims them).
		trimmed := strings.TrimLeft(s, " ")
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	return s
}
