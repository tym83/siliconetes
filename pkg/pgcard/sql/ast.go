package sql

// Expr is an expression node.
type Expr interface{ pos() int }

type (
	Const struct {
		V   Value
		P   int
		Lit bool // written as a bare literal (column name ?column?)
	}
	ColRef struct {
		Table, Name string
		P           int
	}
	Param struct {
		N int
		P int
	}
	Unary struct {
		Op string
		X  Expr
		P  int
	}
	Binary struct {
		Op   string
		L, R Expr
		P    int
	}
	BoolOp struct {
		And  bool
		L, R Expr
		P    int
	}
	Not struct {
		X Expr
		P int
	}
	IsNull struct {
		X   Expr
		Not bool
		P   int
	}
	IsBool struct {
		X    Expr
		What string // true, false, unknown
		Not  bool
		P    int
	}
	Distinct struct {
		L, R Expr
		Not  bool
		P    int
	}
	Cast struct {
		X    Expr
		Type TypeName
		P    int
	}
	Func struct {
		Name     string
		Args     []Expr
		Star     bool
		Distinct bool
		P        int
	}
	Case struct {
		Arg   Expr
		Whens [][2]Expr
		Else  Expr
		P     int
	}
	In struct {
		X    Expr
		List []Expr
		Not  bool
		P    int
	}
	Between struct {
		X, Lo, Hi Expr
		Not       bool
		P         int
	}
	Like struct {
		X, Pat Expr
		Not    bool
		ILike  bool
		P      int
	}
	Star struct {
		Table string
		P     int
	}
)

func (e *Const) pos() int    { return e.P }
func (e *ColRef) pos() int   { return e.P }
func (e *Param) pos() int    { return e.P }
func (e *Unary) pos() int    { return e.P }
func (e *Binary) pos() int   { return e.P }
func (e *BoolOp) pos() int   { return e.P }
func (e *Not) pos() int      { return e.P }
func (e *IsNull) pos() int   { return e.P }
func (e *IsBool) pos() int   { return e.P }
func (e *Distinct) pos() int { return e.P }
func (e *Cast) pos() int     { return e.P }
func (e *Func) pos() int     { return e.P }
func (e *Case) pos() int     { return e.P }
func (e *In) pos() int       { return e.P }
func (e *Between) pos() int  { return e.P }
func (e *Like) pos() int     { return e.P }
func (e *Star) pos() int     { return e.P }

// TypeName is a parsed type reference.
type TypeName struct {
	Name string // canonical: int2, int4, int8, bool, text, numeric, float8, ...
	OID  uint32 // 0 if the type is not supported
	P    int
}

// Stmt is a statement node.
type Stmt interface{}

type Target struct {
	X     Expr
	Alias string
}

type FromItem struct {
	Func       *Func // table function
	Table      string
	Alias      string
	ColAliases []string
	Sub        *SelectStmt
	P          int
}

type OrderItem struct {
	X    Expr
	Desc bool
	// NullsFirst is meaningful when NullsSet; by default NULLs sort as the
	// largest value (last for ASC, first for DESC)
	NullsSet, NullsFirst bool
}

type SelectStmt struct {
	Distinct bool
	Targets  []Target
	From     []FromItem
	Where    Expr
	GroupBy  []Expr
	Having   Expr
	OrderBy  []OrderItem
	Limit    Expr
	Offset   Expr
	Values   [][]Expr // VALUES lists
	P        int
}

type InsertStmt struct {
	Table     string
	TableP    int
	Cols      []string
	ColPos    []int
	Values    [][]Expr // nil element = DEFAULT
	Select    *SelectStmt
	Returning []Target
}

type SetClause struct {
	Col string
	X   Expr
	P   int
}

type UpdateStmt struct {
	Table, Alias string
	TableP       int
	Sets         []SetClause
	Where        Expr
	Returning    []Target
}

type DeleteStmt struct {
	Table, Alias string
	TableP       int
	Where        Expr
	Returning    []Target
}

type ColDef struct {
	Name    string
	Type    TypeName
	NotNull bool
	Default Expr
}

type CreateTableStmt struct {
	Name        string
	Cols        []ColDef
	IfNotExists bool
	Temp        bool
}

type DropTableStmt struct {
	Names    []string
	IfExists bool
}

type TransStmt struct {
	Kind string // begin, commit, rollback
	Iso  string
}

type SetStmt struct {
	Name, Value string
	Local       bool
}

type ShowStmt struct{ Name string }

type UtilityStmt struct{ Tag string } // accepted and ignored (VACUUM, ANALYZE)

type TruncateStmt struct{ Names []string }

type CreateDatabaseStmt struct{ Name, Owner string }

type CreateRoleStmt struct {
	Name, Password string
	Login          bool
}

type EmptyStmt struct{}

type CopyStmt struct {
	Table  string
	TableP int
	Cols   []string
	File   string // server-side file; STDIN is not supported
}

type CreateTableAsStmt struct {
	Name   string
	Select *SelectStmt
}
