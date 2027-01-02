// Package sql is the SQL front end of the PostgreSQL card firmware: a lexer,
// a parser for the supported subset, an expression evaluator with PostgreSQL's
// integer, boolean and text semantics, and an executor on top of engine.
package sql

import "fmt"

// Error is a PostgreSQL ErrorResponse.
type Error struct {
	Severity string
	Code     string // SQLSTATE
	Msg      string
	Detail   string
	Hint     string
	Pos      int // 1-based character position in the query, 0 if none
}

func (e *Error) Error() string { return e.Msg }

// SQLSTATE codes used by the firmware (src/backend/utils/errcodes.txt).
const (
	CodeSyntax            = "42601"
	CodeUndefinedTable    = "42P01"
	CodeUndefinedColumn   = "42703"
	CodeUndefinedFunction = "42883"
	CodeDuplicateTable    = "42P07"
	CodeDatatypeMismatch  = "42804"
	CodeAmbiguousColumn   = "42702"
	CodeInvalidText       = "22P02"
	CodeOutOfRange        = "22003"
	CodeDivByZero         = "22012"
	CodeNotNull           = "23502"
	CodeFeature           = "0A000"
	CodeInFailedXact      = "25P02"
	CodeSerialization     = "40001"
	CodeReadOnly          = "25006"
	CodeUndefinedObject   = "42704"
	CodeGrouping          = "42803"
	CodeInvalidParam      = "22023"
	CodeCardinality       = "21000"
)

func errf(code string, pos int, format string, a ...any) *Error {
	return &Error{Severity: "ERROR", Code: code, Msg: fmt.Sprintf(format, a...), Pos: pos}
}

func unsupported(pos int, what string) *Error {
	return errf(CodeFeature, pos, "%s is not supported by the siliconetes PostgreSQL card", what)
}
