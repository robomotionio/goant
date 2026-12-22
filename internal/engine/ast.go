package engine

// Port of ant src/silver/ast.h — the uniform AST node. A single Node struct
// with a Kind discriminator and generic child slots (Left/Right/Cond/Body/
// Args, Init/Update, Catch/Finally) keeps the recursive-descent parser port
// mechanical, exactly as in ant.

// NodeKind enumerates AST node types (ant sv_node_type_t). Order is preserved.
type NodeKind uint8

const (
	NNumber NodeKind = iota
	NString
	NBigInt
	NBool
	NNull
	NUndef
	NThis
	NGlobalThis
	NTemplate
	NRegexp
	NIdent
	NBinary
	NUnary
	NUpdate
	NAssign
	NTernary
	NCall
	NNew
	NMember
	NOptional
	NArray
	NObject
	NProperty
	NSpread
	NSequence
	NArrow
	NYield
	NAwait
	NTypeof
	NDelete
	NVoid
	NTaggedTemplate
	NBlock
	NVar
	NVarDecl
	NIf
	NWhile
	NDoWhile
	NFor
	NForIn
	NForOf
	NForAwaitOf
	NReturn
	NBreak
	NContinue
	NThrow
	NTry
	NSwitch
	NCase
	NLabel
	NDebugger
	NEmpty
	NWith
	NFunc
	NClass
	NMethod
	NStaticBlock
	NArrayPat
	NObjectPat
	NRest
	NAssignPat
	NNewTarget
	NImport
	NImportDecl
	NImportSpec
	NExport
	NProgram
	NImportMeta // `import.meta` (module goal only)
	nNodeCount
)

// VarKind is a declaration kind (ant sv_var_kind_t).
type VarKind uint8

const (
	VarVar VarKind = iota
	VarLet
	VarConst
	VarUsing
	VarAwaitUsing
	// varAssign marks destructuring-assignment targets (assign to existing
	// bindings / member references rather than declaring).
	varAssign VarKind = 0xFF
)

// Function/property flags (ant ast.h FN_*).
const (
	fnAsync           = 1 << 0
	fnGenerator       = 1 << 1
	fnArrow           = 1 << 2
	fnGetter          = 1 << 3
	fnSetter          = 1 << 4
	fnStatic          = 1 << 5
	fnComputed        = 1 << 6
	fnMethod          = 1 << 7
	fnColon           = 1 << 8
	fnParen           = 1 << 9
	fnUsesArgs        = 1 << 10
	fnInvalidCooked   = 1 << 11
	fnParseStrict     = 1 << 12
	fnTemplateSegment = 1 << 13
	fnUsesNewTarget   = 1 << 14
	fnClassBody       = 1 << 15
	fnModuleSyntax    = 1 << 16
	fnDerivedCtor     = 1 << 17
	fnInferredName    = 1 << 18 // name came from NamedEvaluation (no self-binding)
	fnClassCtor       = 1 << 19 // a class constructor (must be invoked with new)
	fnFuncExpr        = 1 << 20 // a function expression (immutable self-name binding)
	nodeRestComma     = 1 << 21 // an array literal whose rest element is followed by a comma (invalid as a binding/assignment pattern)
	nodeHasCoverInit  = 1 << 22 // an object literal with a CoverInitializedName (`{x = 1}`) — valid only when reinterpreted as a destructuring pattern
	fnStrHadEscape    = 1 << 23 // a string literal whose raw text contained a backslash (escape or line continuation), so it cannot be a Use Strict Directive
	fnStrLegacyOctal  = 1 << 24 // a string literal whose raw text contained a LegacyOctalEscapeSequence or NonOctalDecimalEscapeSequence (\1–\9, \0 followed by a digit) — a Syntax Error in strict code
	nodeDupProto      = 1 << 25 // an object literal with two `__proto__:` data properties — an error only as a literal, allowed once reinterpreted as a destructuring pattern
	nodeEscapedIdent  = 1 << 26
	// Memo bit for the whole-body scan below: set once scanFunc has answered all
	// three of its questions, so the parser and the compiler — which ask the
	// same questions of the same tree — walk it once between them rather than
	// twice each. The scans were 22% of Octane's code-load, which does nothing
	// but parse and compile.
	fnCodeScanned   = 1 << 28
	fnHasDirectEval = 1 << 31

	// fnAutoAccessor marks a class element declared `accessor x`, which the
	// compiler takes apart into a private field and the pair that reads and writes
	// it (expandAutoAccessors).
	fnAutoAccessor = 1 << 29

	nodeEmptyParens = 1 << 27 // the `()` of an empty arrow parameter list, parsed as NUndef so it is distinguishable from a parameter actually named `undefined` // an identifier written with a Unicode escape, so it is not the terminal symbol it spells (`\u0061sync` is not `async`)
)

// Export flags (ant ast.h EX_*).
const (
	exDefault   = 1 << 0
	exDecl      = 1 << 1
	exNamed     = 1 << 2
	exFrom      = 1 << 3
	exStar      = 1 << 4
	exNamespace = 1 << 5
)

// Node is a single AST node (ant struct sv_ast).
type Node struct {
	Kind    NodeKind
	Op      Token
	Flags   uint32
	VarKind VarKind

	Str string // identifier name, cooked string literal, cooked template seg
	Aux string // raw template segment / regexp flags

	Num float64

	Left  *Node
	Right *Node
	Cond  *Node
	Body  *Node
	Args  []*Node

	CatchParam  *Node
	CatchBody   *Node
	FinallyBody *Node

	Init   *Node // also a class's or class element's decorators, as the Args of an NEmpty
	Update *Node

	Line   uint32
	Col    uint32
	SrcOff uint32
	SrcEnd uint32
}

// exprStmtNodes marks node kinds that may begin an expression statement
// (ant sv_ast_can_be_expression_statement).
var exprStmtNodes = func() [nNodeCount]bool {
	var t [nNodeCount]bool
	for _, k := range []NodeKind{
		NNumber, NString, NBigInt, NBool, NNull, NUndef, NThis, NGlobalThis,
		NTemplate, NRegexp, NIdent, NBinary, NUnary, NUpdate, NAssign, NTernary,
		NCall, NNew, NMember, NOptional, NArray, NObject, NProperty, NSpread,
		NSequence, NArrow, NYield, NAwait, NTypeof, NDelete, NVoid,
		NTaggedTemplate, NImport, NNewTarget, NImportMeta,
	} {
		t[k] = true
	}
	return t
}()

func canBeExpressionStatement(n *Node) bool {
	if n == nil {
		return false
	}
	if (n.Kind == NFunc || n.Kind == NClass) && n.Flags&fnParen != 0 {
		return true
	}
	if n.Kind == NFunc {
		return !(n.Str != "" && n.Flags&fnArrow == 0)
	}
	if int(n.Kind) >= int(nNodeCount) {
		return false
	}
	return exprStmtNodes[n.Kind]
}

// isUseStrict reports whether stmt is a "use strict" directive
// (ant sv_ast_is_use_strict, matching its cooked-string comparison).
func isUseStrict(n *Node) bool {
	return n != nil && n.Kind == NString && n.Str == "use strict" && n.Flags&fnStrHadEscape == 0
}

// bodyHasUseStrict reports whether a function body's directive prologue contains
// a "use strict" directive (a leading run of string-literal statements).
func bodyHasUseStrict(body *Node) bool {
	if body == nil {
		return false
	}
	for _, stmt := range body.Args {
		if stmt == nil {
			continue
		}
		if stmt.Kind != NString {
			return false // prologue ended (a non-string statement, incl. an EmptyStatement)
		}
		if isUseStrict(stmt) {
			return true
		}
	}
	return false
}

// hasNonSimpleParams reports whether any parameter is a rest, default, or
// destructuring binding (i.e. the list is not a simple identifier list). Such a
// list forbids an explicit "use strict" directive in the body.
func hasNonSimpleParams(fn *Node) bool {
	for _, p := range fn.Args {
		if p == nil || p.Kind != NIdent {
			return true
		}
	}
	return false
}

// paramsReferenceName reports whether any parameter node contains the identifier
// `name` (as a binding or a reference), not descending into a nested non-arrow
// function; arrows inherit the enclosing context and are searched. Used to reject
// `await` in the parameters of an async arrow function.
// paramsContainYieldAwaitExpr reports whether any parameter node contains a
// YieldExpression (when yield) or an AwaitExpression (when await). Like
// paramsReferenceName it descends into a nested arrow's PARAMETERS but not its
// body — `(x = () => await v) => {}` is fine because the await is in the inner
// arrow's body — and stops at a nested non-arrow function (its own context).
func paramsContainYieldAwaitExpr(params []*Node, yield, await bool) bool {
	var walk func(n *Node) bool
	walk = func(n *Node) bool {
		if n == nil {
			return false
		}
		switch n.Kind {
		case NYield:
			if yield {
				return true
			}
		case NAwait:
			if await {
				return true
			}
		case NFunc:
			if n.Flags&fnArrow == 0 {
				return false
			}
			for _, a := range n.Args {
				if walk(a) {
					return true
				}
			}
			return false
		}
		if walk(n.Left) || walk(n.Right) || walk(n.Cond) || walk(n.Body) ||
			walk(n.Init) || walk(n.Update) {
			return true
		}
		for _, a := range n.Args {
			if walk(a) {
				return true
			}
		}
		return false
	}
	for _, p := range params {
		if walk(p) {
			return true
		}
	}
	return false
}

func paramsReferenceName(params []*Node, name string) bool {
	var walk func(n *Node) bool
	walk = func(n *Node) bool {
		if n == nil {
			return false
		}
		if n.Kind == NIdent && n.Str == name {
			return true
		}
		if n.Kind == NFunc {
			// A nested non-arrow function has its own context. A nested arrow
			// inherits the await context only for its PARAMETERS, not its body
			// (`() => await` is fine as a default, `(await) => {}` is not), so search
			// its parameters but not its body.
			if n.Flags&fnArrow == 0 {
				return false
			}
			for _, a := range n.Args {
				if walk(a) {
					return true
				}
			}
			return false
		}
		if walk(n.Left) || walk(n.Right) || walk(n.Cond) || walk(n.Body) ||
			walk(n.Init) || walk(n.Update) {
			return true
		}
		for _, a := range n.Args {
			if walk(a) {
				return true
			}
		}
		return false
	}
	for _, p := range params {
		if walk(p) {
			return true
		}
	}
	return false
}

// What scanCode looks for. Three questions about a function's own code that the
// parser and the compiler both ask of every function they see.
const (
	scanArguments  = 1 << iota // an `arguments` reference
	scanNewTarget              // a new.target reference
	scanDirectEval             // a syntactic `eval(…)` call

	scanAll = scanArguments | scanNewTarget | scanDirectEval

	// scanInArrow is not a question but a note to the walk: this is the code of an
	// arrow inside the function being asked about.
	scanInArrow = 1 << 3
)

// scanCode walks a subtree once and reports which of the three it contains.
//
// One walk, not three. Each question used to have its own recursive pass over
// the same nodes, and on a workload that is nothing but parse and compile —
// Octane's code-load — the three passes together were nine percent of the run.
// They differ only in where they stop, so the stopping rule rides along as a
// mask that narrows on the way down:
//
//	arguments   a non-arrow function binds its own, so its body is out of scope;
//	            its parameter defaults are not (ant ast_references_arguments).
//	new.target  a non-arrow function has its own — nothing inside it counts.
//	eval        every function form and every class body is its own variable
//	            environment, so an eval nested in one is not this one's.
//
// want is what the caller still cares about; the result is a subset of it, and
// the walk stops as soon as it has found all of it.
func scanCode(n *Node, want int) int {
	if n == nil || want&scanAll == 0 {
		return 0
	}
	found := 0
	switch n.Kind {
	case NIdent:
		if n.Str == "arguments" {
			found = want & scanArguments
		}
	case NNewTarget:
		found = want & scanNewTarget
	case NCall:
		// Deliberately syntactic and over-approximate: a local binding named
		// `eval` makes this call indirect, and a false positive costs one
		// object allocation per call to a function that never uses it.
		if l := n.Left; l != nil && l.Kind == NIdent && l.Str == "eval" {
			// The string may mention `arguments`, and then it is a binding of this
			// function's it borrows.
			found = want & (scanDirectEval | scanArguments)
			if want&scanInArrow != 0 {
				// Likewise the new.target an arrow takes from the function around it.
				// (In the function's own code the eval is handed the frame's.)
				found |= want & scanNewTarget
			}
		}
	case NFunc:
		if n.Flags&fnArrow == 0 {
			if want &= scanArguments; want == 0 {
				return 0
			}
			for _, a := range n.Args {
				if scanCode(a, want) != 0 {
					return scanArguments
				}
			}
			return 0
		}
		want = want&^scanDirectEval | scanInArrow
	case NClass:
		want &^= scanDirectEval
	}
	if want &^= found; want&scanAll == 0 {
		return found
	}
	for _, c := range []*Node{n.Left, n.Right, n.Cond, n.Body,
		n.Init, n.Update, n.CatchParam, n.CatchBody, n.FinallyBody} {
		if f := scanCode(c, want); f != 0 {
			found |= f
			if want &^= f; want&scanAll == 0 {
				return found
			}
		}
	}
	for _, a := range n.Args {
		if f := scanCode(a, want); f != 0 {
			found |= f
			if want &^= f; want&scanAll == 0 {
				return found
			}
		}
	}
	return found
}

// scanFunc answers all three questions about one function and records them on
// the node. Called once per function, by whichever of the parser and the
// compiler asks first.
func scanFunc(n *Node) {
	n.Flags |= fnCodeScanned
	found := scanCode(n.Body, scanAll)
	for _, p := range n.Args {
		want := scanAll &^ found
		if want == 0 {
			break
		}
		// A parameter default is evaluated after the arguments object exists, so
		// `function (x = arguments[2])` needs one. A bare identifier parameter is
		// a binding name rather than a reference — a parameter merely *named*
		// `arguments` shadows the object instead of using it.
		w := want & (scanDirectEval | scanNewTarget)
		if p != nil && p.Kind != NIdent {
			w |= want & scanArguments
		}
		found |= scanCode(p, w)
	}
	if found&scanArguments != 0 {
		n.Flags |= fnUsesArgs
	}
	if found&scanNewTarget != 0 {
		n.Flags |= fnUsesNewTarget
	}
	if found&scanDirectEval != 0 {
		n.Flags |= fnHasDirectEval
	}
}

// funcUsesArguments reports whether a non-arrow function needs an `arguments`
// binding: its body reads the name, or a parameter default does.
func funcUsesArguments(n *Node) bool {
	if n.Flags&fnCodeScanned == 0 {
		scanFunc(n)
	}
	return n.Flags&fnUsesArgs != 0
}

// funcUsesNewTarget reports whether the function's body mentions new.target,
// counting a nested arrow's mention as its own — an arrow has none of its own
// and captures the enclosing binding.
func funcUsesNewTarget(n *Node) bool {
	if n.Flags&fnCodeScanned == 0 {
		scanFunc(n)
	}
	return n.Flags&fnUsesNewTarget != 0
}

// funcHasDirectEval reports whether the function's own code — its body or its
// parameter list, not a nested function — contains a direct `eval(…)` call.
func funcHasDirectEval(n *Node) bool {
	if n.Flags&fnCodeScanned == 0 {
		scanFunc(n)
	}
	return n.Flags&fnHasDirectEval != 0
}

// programIsStrict reports whether the program's directive prologue contains a
// "use strict" directive. A non-string statement — including an EmptyStatement
// (`;`) — is not part of the prologue and ends it.
func programIsStrict(program *Node) bool {
	if program == nil {
		return false
	}
	for _, stmt := range program.Args {
		if stmt == nil {
			continue
		}
		if stmt.Kind != NString {
			return false
		}
		if stmt.Str == "use strict" && stmt.Flags&fnStrHadEscape == 0 {
			return true
		}
	}
	return false
}

// collectVarFuncNames gathers `var` and function-declaration names hoisted to
// the enclosing function/script scope (recursing through blocks and control
// structures, but NOT into nested functions).
// collectBodyVarNames collects the VarDeclaredNames of a statement — the names
// introduced by `var` declarations anywhere within it, not descending into a
// nested function (a separate var scope). Block-level function and class
// declarations are lexical, not var-scoped, so they are excluded; this is used
// to detect a for-head lexical name that a body `var` would shadow.
func collectBodyVarNames(n *Node, out map[string]bool) {
	if n == nil {
		return
	}
	switch n.Kind {
	case NVar:
		if n.VarKind == VarVar {
			for _, d := range n.Args {
				if d != nil {
					collectBindingNames(d.Left, out)
				}
			}
		}
	case NBlock, NCase, NProgram, NSwitch:
		for _, s := range n.Args {
			collectBodyVarNames(s, out)
		}
	case NIf:
		collectBodyVarNames(n.Left, out)
		collectBodyVarNames(n.Right, out)
	case NWhile, NDoWhile, NWith, NLabel:
		collectBodyVarNames(n.Body, out)
	case NFor, NForIn, NForOf:
		collectBodyVarNames(n.Init, out)
		collectBodyVarNames(n.Left, out)
		collectBodyVarNames(n.Body, out)
	case NTry:
		collectBodyVarNames(n.Body, out)
		collectBodyVarNames(n.CatchBody, out)
		collectBodyVarNames(n.FinallyBody, out)
	}
}

func collectVarFuncNames(stmts []*Node, out map[string]bool) {
	collectVarFuncNamesMode(stmts, out, false)
}

// collectVarFuncNamesMode is collectVarFuncNames with the Annex B.3.3 extension
// switched off: in STRICT code a block-level FunctionDeclaration binds only in
// its block, so it contributes no var-scoped name.
func collectVarFuncNamesMode(stmts []*Node, out map[string]bool, strict bool) {
	shadow := map[string]bool{}
	lexNamesOfList(stmts, shadow)
	for _, n := range stmts {
		collectVarFuncNamesNode(n, out, true, shadow, strict)
	}
}

// lexNamesOfList adds the let/const/class/using names lexically declared directly
// in a statement list to out. It is the Annex B.3.3 "shadow" set: a nested
// block-level function is var-hoisted to the enclosing scope only when no such
// name in an intervening block shares its identifier (otherwise the equivalent
// `var` would be an early error and the web-compat extension is skipped).
func lexNamesOfList(stmts []*Node, out map[string]bool) {
	for _, s := range stmts {
		if s == nil {
			continue
		}
		switch s.Kind {
		case NVar:
			if s.VarKind == VarLet || s.VarKind == VarConst ||
				s.VarKind == VarUsing || s.VarKind == VarAwaitUsing {
				for _, d := range s.Args {
					if d != nil {
						collectBindingNames(d.Left, out)
					}
				}
			}
		case NClass:
			if s.Str != "" {
				out[s.Str] = true
			}
		}
	}
}

// lexNamesOfForHead adds the let/const names bound by a for/for-in/for-of head.
func lexNamesOfForHead(head *Node, out map[string]bool) {
	if head != nil && head.Kind == NVar &&
		(head.VarKind == VarLet || head.VarKind == VarConst) {
		for _, d := range head.Args {
			if d != nil {
				collectBindingNames(d.Left, out)
			}
		}
	}
}

// shadowUnion returns a copy of shadow with names added by add.
func shadowUnion(shadow map[string]bool, add func(map[string]bool)) map[string]bool {
	inner := make(map[string]bool, len(shadow)+2)
	for k := range shadow {
		inner[k] = true
	}
	add(inner)
	return inner
}

// collectBindingNames adds every identifier bound by a binding target — a plain
// name or an array/object destructuring pattern (with defaults and rest) — to
// out. Used so `var` names in a pattern are hoisted (pre-declared) like a plain
// `var name`, which strict-mode resolution requires.
func collectBindingNames(pat *Node, out map[string]bool) {
	if pat == nil {
		return
	}
	switch pat.Kind {
	case NIdent:
		out[pat.Str] = true
	case NArray:
		for _, e := range pat.Args {
			collectBindingNames(e, out)
		}
	case NObject:
		for _, prop := range pat.Args {
			if prop == nil {
				continue
			}
			if prop.Kind == NSpread || prop.Kind == NRest {
				collectBindingNames(prop.Right, out)
				continue
			}
			collectBindingNames(prop.Right, out)
		}
	case NAssignPat:
		collectBindingNames(pat.Left, out)
	case NAssign:
		if pat.Op == TokAssign {
			collectBindingNames(pat.Left, out)
		}
	case NRest, NSpread:
		collectBindingNames(pat.Right, out)
	}
}

// collectVarFuncNamesNode collects the names that a top-level slice binds
// globally: var declarations (which hoist through every nested construct),
// top-level function/class declarations, and — inside nested blocks — only
// Annex B plain FunctionDeclarations. A class, async function, or generator
// declaration nested in a block is lexically block-scoped and must NOT leak to
// the global scope, so it is collected only when topLevel is true.
func collectVarFuncNamesNode(n *Node, out map[string]bool, topLevel bool, shadow map[string]bool, strict bool) {
	if n == nil {
		return
	}
	switch n.Kind {
	case NFunc:
		if n.Str != "" && n.Flags&fnArrow == 0 && (topLevel || !strict) &&
			(topLevel || n.Flags&(fnAsync|fnGenerator) == 0) {
			// Annex B.3.3: a nested block-level FunctionDeclaration is var-hoisted
			// only when replacing it with `var F` would not be an early error — i.e.
			// no intervening let/const/class/using in an enclosing block shadows F.
			if topLevel || !shadow[n.Str] {
				out[n.Str] = true
			}
		}
	case NVar:
		if n.VarKind == VarVar {
			for _, d := range n.Args {
				if d != nil {
					collectBindingNames(d.Left, out)
				}
			}
		}
	case NClass:
		// Class declarations are lexically scoped; the slice binds only a
		// top-level one globally. A class nested in a block does not leak.
		if topLevel && n.Str != "" {
			out[n.Str] = true
		}
	case NBlock:
		inner := shadowUnion(shadow, func(m map[string]bool) { lexNamesOfList(n.Args, m) })
		for _, s := range n.Args {
			collectVarFuncNamesNode(s, out, false, inner, strict)
		}
	case NProgram:
		for _, s := range n.Args {
			collectVarFuncNamesNode(s, out, topLevel, shadow, strict)
		}
	case NLabel:
		// A labelled statement stays at the enclosing level (a top-level
		// `l: function f(){}` still hoists).
		collectVarFuncNamesNode(n.Body, out, topLevel, shadow, strict)
	case NIf:
		collectVarFuncNamesNode(n.Left, out, false, shadow, strict)
		collectVarFuncNamesNode(n.Right, out, false, shadow, strict)
	case NWhile, NDoWhile, NWith:
		collectVarFuncNamesNode(n.Body, out, false, shadow, strict)
	case NFor, NForIn, NForOf:
		// A lexical for-head binding shadows a body block-function of the same name.
		inner := shadowUnion(shadow, func(m map[string]bool) {
			lexNamesOfForHead(n.Init, m)
			lexNamesOfForHead(n.Left, m)
		})
		collectVarFuncNamesNode(n.Init, out, false, inner, strict)
		collectVarFuncNamesNode(n.Left, out, false, inner, strict)
		collectVarFuncNamesNode(n.Body, out, false, inner, strict)
	case NTry:
		collectVarFuncNamesNode(n.Body, out, false, shadow, strict)
		// A *destructuring* catch parameter shadows a same-named block-level function
		// in the catch body (B.3.4's catch/var coexistence applies only to a simple
		// identifier catch parameter).
		catchShadow := shadow
		if n.CatchParam != nil && (n.CatchParam.Kind == NArray || n.CatchParam.Kind == NObject) {
			catchShadow = shadowUnion(shadow, func(m map[string]bool) { collectBindingNames(n.CatchParam, m) })
		}
		collectVarFuncNamesNode(n.CatchBody, out, false, catchShadow, strict)
		collectVarFuncNamesNode(n.FinallyBody, out, false, shadow, strict)
	case NSwitch:
		// A CaseBlock is a single lexical scope spanning all clauses.
		inner := shadowUnion(shadow, func(m map[string]bool) {
			for _, cse := range n.Args {
				if cse != nil {
					lexNamesOfList(cse.Args, m)
				}
			}
		})
		for _, s := range n.Args {
			collectVarFuncNamesNode(s, out, false, inner, strict)
		}
	case NCase:
		// The enclosing switch already folded every clause's lexicals into shadow.
		for _, s := range n.Args {
			collectVarFuncNamesNode(s, out, false, shadow, strict)
		}
	}
}

func programHasModuleSyntax(program *Node) bool {
	if program == nil || program.Kind != NProgram {
		return false
	}
	for _, stmt := range program.Args {
		if stmt != nil && (stmt.Kind == NImportDecl || stmt.Kind == NExport) {
			return true
		}
	}
	return false
}
