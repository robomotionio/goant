package engine

import "strconv"

// Decorators and auto-accessors (the decorators proposal).
//
// A decorated class is defined in three steps rather than the usual one: first
// everything is evaluated in source order — decorators, then computed keys, then
// the methods' closures; then the decorators are applied, static elements before
// instance ones and methods before fields; and only then does anything exist on
// the class. A class without decorators never comes here, except to have its
// auto-accessors taken apart.

// OpDecorate's operations, in its first operand byte.
const (
	decApply    = iota // [key, value, decorators, extra, inits] -> [value]
	decRunExtra        // [this, extra] -> []
	decRunInits        // [value, this, inits] -> [value]
	decPrepare         // [home, key, func] -> [func]: name it from the key and home it
	decDefine          // [home, key, func] -> []
)

// What is being decorated, in the low bits of OpDecorate's second byte. The
// first three are DEFINE_METHOD_COMP's numbering.
const (
	decMethod = iota
	decGetter
	decSetter
	decField
	decAccessor
	decClass

	decKindMask = 7
	decStatic   = 8
	decPrivate  = 16
)

var decKindNames = [...]string{"method", "getter", "setter", "field", "accessor", "class"}

// ---- compiling ----

// autoAccessor is what one `accessor x = v` element expands to.
type autoAccessor struct {
	decl, storage, getter, setter *Node
	keySlot                       string // the class-scope local with a computed key's value
}

// expandAutoAccessors replaces each `accessor x = v` of a class body with a
// private field holding the value and a getter and a setter for it, and returns
// nil if there are none. The field's name has a space in it, which keeps it apart
// from any the source could declare.
func expandAutoAccessors(members []*Node) ([]*Node, map[*Node]*autoAccessor) {
	var of map[*Node]*autoAccessor
	var out []*Node
	for i, m := range members {
		if m.Flags&fnAutoAccessor == 0 {
			if of != nil {
				out = append(out, m)
			}
			continue
		}
		if of == nil {
			of = map[*Node]*autoAccessor{}
			out = append(out, members[:i]...)
		}
		id := strconv.Itoa(i)
		name := "#" + id + " accessor storage"
		member := func() *Node {
			return &Node{Kind: NMember, Left: &Node{Kind: NThis}, Right: mkIdent(name)}
		}
		base := m.Flags &^ fnAutoAccessor
		fn := func(params []*Node, stmt *Node) *Node {
			return &Node{Kind: NFunc, Flags: fnMethod | fnClassBody, Args: params,
				Body: &Node{Kind: NBlock, Args: []*Node{stmt}}, SrcOff: m.SrcOff, SrcEnd: m.SrcEnd}
		}
		a := &autoAccessor{
			decl:    m,
			storage: &Node{Kind: NMethod, Flags: base &^ fnComputed, Left: mkIdent(name), Right: m.Right},
			getter: &Node{Kind: NMethod, Flags: base | fnGetter, Left: m.Left,
				Right: fn(nil, &Node{Kind: NReturn, Right: member()})},
			setter: &Node{Kind: NMethod, Flags: base | fnSetter, Left: m.Left,
				Right: fn([]*Node{mkIdent("value")},
					&Node{Kind: NAssign, Op: TokAssign, Left: member(), Right: mkIdent("value")})},
		}
		if m.Flags&fnComputed != 0 {
			a.keySlot = "*acckey" + id + "*"
		} else if key, ok := propKeyName(m.Left); ok {
			nameAnonExpr(m.Right, key)
		}
		of[a.storage], of[a.getter], of[a.setter] = a, a, a
		out = append(out, a.getter, a.setter, a.storage)
	}
	return out, of
}

// elementDecorators returns the decorators written on a class element.
func elementDecorators(m *Node) []*Node {
	if m == nil || m.Init == nil {
		return nil
	}
	return m.Init.Args
}

// emitScoped reads one of the class definition's own locals, from the function
// evaluating it or from inside the constructor.
func (c *compiler) emitScoped(name string) {
	if slot := c.resolveLocal(name); slot >= 0 {
		c.emitOpU16(OpGetLocal, uint16(slot))
	} else if uv := c.resolveUpvalue(name); uv >= 0 {
		c.emitOpU16(OpGetUpval, uint16(uv))
	} else {
		c.errorf("unresolved class definition binding %s", name)
	}
}

func (c *compiler) emitDecorate(op, flags byte) {
	c.emit(OpDecorate)
	c.emitByte(op)
	c.emitByte(flags)
}

// emitDecorators evaluates a decorator list to an array of receiver, function
// pairs: `@a.b` is called on a.
func (c *compiler) emitDecorators(list []*Node) {
	for _, d := range list {
		if d.Kind == NMember && d.Flags&fnParen == 0 {
			name := "*decthis" + strconv.Itoa(len(c.locals)) + "*"
			slot := c.addLocal(name, false)
			c.compileExpr(d.Left)
			c.emit(OpDup)
			c.emitOpU16(OpPutLocal, uint16(slot))
			ref := *d
			ref.Left = mkIdent(name)
			c.compileExpr(&ref)
			continue
		}
		c.emit(OpUndef)
		c.compileExpr(d)
	}
	c.emit(OpArray)
	c.emitU16(uint16(2 * len(list)))
}

// staticElement is a static field or static block, run once the class's methods
// are all defined.
type staticElement struct {
	m       *Node
	keySlot int // the local holding a computed key, or -1
	name    string
}

// decInitsName and decExtraName are the class-scope locals of the i'th decorated
// field: the functions its initial value goes through, and those its decorators
// asked to have run once it is defined.
func decInitsName(i int) string { return "*decinits" + strconv.Itoa(i) + "*" }
func decExtraName(i int) string { return "*decextra" + strconv.Itoa(i) + "*" }

// The same, for all the class's instance methods and all its static ones.
const (
	decInstanceExtra = "*decinstance*"
	decStaticExtra   = "*decstatic*"
)

// declareDecoratorSlots sets up the locals the constructor has to be able to
// capture, and returns the number of each decorated field.
func (c *compiler) declareDecoratorSlots(members []*Node, accessors map[*Node]*autoAccessor) map[*Node]int {
	empty := func(name string) {
		slot := c.addLocal(name, false)
		c.emit(OpArray)
		c.emitU16(0)
		c.emitOpU16(OpPutLocal, uint16(slot))
	}
	empty(decInstanceExtra)
	empty(decStaticExtra)
	fields := map[*Node]int{}
	for i, m := range members {
		src := m
		if a := accessors[m]; a != nil && m == a.storage {
			src = a.decl
		}
		if isClassFieldMember(m) && len(elementDecorators(src)) > 0 {
			fields[m] = i
			empty(decInitsName(i))
			empty(decExtraName(i))
		}
	}
	return fields
}

// compileDecoratedElements defines the elements of a class at least one of which
// is decorated, and returns the static ones left to initialize.
func (c *compiler) compileDecoratedElements(members []*Node, accessors map[*Node]*autoAccessor,
	fieldKeys, fields map[*Node]int, protoSlot, ctorSlot int) (static []staticElement) {

	type element struct {
		m       *Node
		flags   byte
		keySlot int // a computed key, else -1
		name    string
		fnSlot  int // method, getter or setter, or an accessor's getter
		setSlot int // an accessor's setter
		decs    int // its decorators, else -1
		field   int // a field's number, else -1
	}
	var elems []*element
	scratch := func() int { return c.tempLocal() }

	// 1. Evaluate.
	for _, m := range members {
		if m.Kind == NStaticBlock {
			static = append(static, staticElement{m: m, keySlot: -1})
			continue
		}
		if m.Kind != NMethod || m.Flags&(fnStatic|fnComputed) == 0 && isCtorKey(m.Left) {
			continue
		}
		acc := accessors[m]
		el := &element{m: m, keySlot: -1, decs: -1, field: -1}
		if m.Flags&fnStatic != 0 {
			el.flags |= decStatic
		}
		if isPrivateMemberProp(m.Left) {
			el.flags |= decPrivate
		}
		if m.Flags&fnComputed == 0 {
			el.name, _ = propKeyName(m.Left)
		}
		if acc != nil && m == acc.storage {
			// Its decorators were the getter's to take.
			if m.Flags&fnStatic != 0 {
				static = append(static, staticElement{m: m, keySlot: -1, name: el.name})
			}
			continue
		}
		if acc != nil && len(elementDecorators(acc.decl)) > 0 {
			if m == acc.setter {
				continue // done together with the getter
			}
			el.flags |= decAccessor
			el.field = fields[acc.storage]
		}
		decorators := elementDecorators(m)
		if acc != nil && m == acc.getter {
			decorators = elementDecorators(acc.decl)
		}
		if len(decorators) > 0 {
			el.decs = scratch()
			c.emitDecorators(decorators)
			c.emitOpU16(OpPutLocal, uint16(el.decs))
		}
		if m.Flags&fnComputed != 0 {
			el.keySlot = scratch()
			if i, ok := fieldKeys[m]; ok {
				el.keySlot = c.resolveLocal(fieldKeySlotName(i))
			}
			c.compileClassKey(m, accessors)
			c.emitOpU16(OpPutLocal, uint16(el.keySlot))
		}
		if isClassFieldMember(m) {
			el.flags |= decField
			if i, ok := fields[m]; ok {
				el.field = i
			}
			if m.Flags&fnStatic != 0 {
				static = append(static, staticElement{m: m, keySlot: el.keySlot, name: el.name})
			}
			elems = append(elems, el)
			continue
		}
		target := protoSlot
		if m.Flags&fnStatic != 0 {
			target = ctorSlot
		}
		closure := func(m *Node) int {
			slot := scratch()
			prefix, kind := "", byte(decMethod)
			if m.Flags&fnGetter != 0 {
				prefix, kind = "get ", decGetter
			} else if m.Flags&fnSetter != 0 {
				prefix, kind = "set ", decSetter
			}
			c.emitOpU16(OpGetLocal, uint16(target))
			if el.flags&decPrivate != 0 {
				if m.Right.Str == "" {
					m.Right.Str = prefix + m.Left.Str
					m.Right.Flags |= fnInferredName
				}
				c.compileFunc(m.Right)
				c.emit(OpSetHomeObj)
				c.emitOpU16(OpPutLocal, uint16(slot))
				c.emit(OpPop)
				return slot
			}
			c.emitClassKey(el.keySlot, el.name)
			c.compileFunc(m.Right)
			c.emitDecorate(decPrepare, kind)
			c.emitOpU16(OpPutLocal, uint16(slot))
			return slot
		}
		el.fnSlot = closure(m)
		if el.flags&decKindMask == decAccessor {
			el.setSlot = closure(acc.setter)
		} else if m.Flags&fnGetter != 0 {
			el.flags |= decGetter
		} else if m.Flags&fnSetter != 0 {
			el.flags |= decSetter
		}
		elems = append(elems, el)
	}

	// 2. Apply, and define what is not a field.
	define := func(el *element, m *Node, kind byte, slot int) {
		if el.flags&decPrivate != 0 {
			if el.flags&decStatic == 0 {
				// What the constructor installs on each instance.
				c.emitOpU16(OpGetLocal, uint16(slot))
				c.emitOpU16(OpPutLocal, uint16(c.resolveLocal(c.privMethodSlotName(m))))
				return
			}
			c.emitOpU16(OpGetLocal, uint16(ctorSlot))
			c.emitOpU16(OpGetLocal, uint16(slot))
			c.emit(OpDefineMethod)
			c.emitU32(uint32(c.constant(c.rt.internString(c.privateKey(el.name)))))
			c.emitByte(kind | 8) // homed already
			c.emit(OpPop)
			return
		}
		target := protoSlot
		if el.flags&decStatic != 0 {
			target = ctorSlot
		}
		c.emitOpU16(OpGetLocal, uint16(target))
		c.emitClassKey(el.keySlot, el.name)
		c.emitOpU16(OpGetLocal, uint16(slot))
		c.emitDecorate(decDefine, kind)
	}
	apply := func(el *element) {
		kind := el.flags & decKindMask
		if el.decs >= 0 {
			c.emitClassKey(el.keySlot, c.privateKey(el.name))
			switch kind {
			case decField:
				c.emit(OpUndef)
			case decAccessor:
				c.emitOpU16(OpGetLocal, uint16(el.fnSlot))
				c.emitOpU16(OpGetLocal, uint16(el.setSlot))
				c.emit(OpArray)
				c.emitU16(2)
			default:
				c.emitOpU16(OpGetLocal, uint16(el.fnSlot))
			}
			c.emitOpU16(OpGetLocal, uint16(el.decs))
			switch {
			case el.field >= 0:
				c.emitScoped(decExtraName(el.field))
				c.emitScoped(decInitsName(el.field))
			case el.flags&decStatic != 0:
				c.emitScoped(decStaticExtra)
				c.emit(OpUndef)
			default:
				c.emitScoped(decInstanceExtra)
				c.emit(OpUndef)
			}
			c.emitDecorate(decApply, el.flags)
			switch kind {
			case decField:
				c.emit(OpPop)
			case decAccessor:
				for i, slot := range []int{el.fnSlot, el.setSlot} {
					c.emit(OpDup)
					c.compileNumberLiteral(float64(i))
					c.emit(OpGetElem)
					c.emitOpU16(OpPutLocal, uint16(slot))
				}
				c.emit(OpPop)
			default:
				c.emitOpU16(OpPutLocal, uint16(el.fnSlot))
			}
		}
		switch kind {
		case decField:
		case decAccessor:
			define(el, el.m, decGetter, el.fnSlot)
			define(el, accessors[el.m].setter, decSetter, el.setSlot)
		default:
			define(el, el.m, kind, el.fnSlot)
		}
	}
	for _, fieldsNow := range []bool{false, true} {
		for _, staticNow := range []bool{true, false} {
			for _, el := range elems {
				if (el.flags&decKindMask == decField) == fieldsNow && (el.flags&decStatic != 0) == staticNow {
					apply(el)
				}
			}
		}
	}
	return static
}

// emitClassKey pushes an element's key: a local that has it already, or a name.
func (c *compiler) emitClassKey(slot int, name string) {
	if slot >= 0 {
		c.emitOpU16(OpGetLocal, uint16(slot))
		return
	}
	c.emitConst(c.rt.internString(name))
}

// compileClassKey evaluates a computed element name. An auto-accessor's is
// evaluated for the getter, which comes first, and kept for the rest.
func (c *compiler) compileClassKey(m *Node, accessors map[*Node]*autoAccessor) {
	a := accessors[m]
	if a == nil {
		c.compileExpr(m.Left)
		c.emit(OpToPropkey)
		return
	}
	if m == a.getter {
		c.compileExpr(m.Left)
		c.emit(OpToPropkey)
		c.emit(OpDup)
		c.emitOpU16(OpPutLocal, uint16(c.resolveLocal(a.keySlot)))
		return
	}
	c.emitScoped(a.keySlot)
}

// emitFieldDecoration follows the evaluation of a field's initial value, which is
// on the stack: an anonymous function in a computed accessor takes its name, and
// a decorated field's value goes through its initializers.
func (c *compiler) emitFieldDecoration(m *Node, loadThis func()) {
	if name := c.accessorKeys[m]; name != "" && isAnonFuncDef(m.Right) {
		c.emitScoped(name)
		c.emit(OpSwap)
		c.emit(OpSetNameComp)
		c.emit(OpNipCatch) // drop the key from under the value
	}
	if i, ok := c.fieldDecor[m]; ok {
		loadThis()
		c.emitScoped(decInitsName(i))
		c.emitDecorate(decRunInits, 0)
	}
}

// emitFieldExtras runs what the decorators of a field just defined asked for.
func (c *compiler) emitFieldExtras(m *Node, loadThis func()) {
	if i, ok := c.fieldDecor[m]; ok {
		loadThis()
		c.emitScoped(decExtraName(i))
		c.emitDecorate(decRunExtra, 0)
	}
}

// ---- running ----

// decorate performs OpDecorate over the operands on top of the stack, and
// returns how many of them it consumed and the value to leave, if any.
func (rt *Runtime) decorate(op, flags byte, st []Value, privEnv *privScope) (pops int, out Value, push bool, e *ThrowError) {
	n := len(st)
	switch op {
	case decApply:
		out, e = rt.applyDecorators(flags, st[n-5], st[n-4], st[n-3], st[n-2], st[n-1], privEnv)
		return 5, out, true, e
	case decRunExtra:
		this := st[n-2]
		for _, f := range rt.decoratorList(st[n-1]) {
			if _, e := rt.callValue(f, this, nil); e != nil {
				return 2, 0, false, e
			}
		}
		return 2, 0, false, nil
	case decRunInits:
		v, this := st[n-3], st[n-2]
		for _, f := range rt.decoratorList(st[n-1]) {
			if v, e = rt.callValue(f, this, []Value{v}); e != nil {
				return 3, 0, false, e
			}
		}
		return 3, v, true, nil
	case decPrepare:
		home, key, fn := st[n-3], st[n-2], st[n-1]
		rt.setMethodHome(fn, home)
		rt.nameMethodFromKey(fn, key, [...]string{"", "get ", "set "}[flags])
		return 3, fn, true, nil
	default: // decDefine
		return 3, 0, false, rt.defineMethodComputed(st[n-3], st[n-2], st[n-1], flags)
	}
}

// decoratorList returns the elements of one of the definition's own arrays.
func (rt *Runtime) decoratorList(v Value) []Value {
	if o := rt.objPtr(v); o != nil {
		return append([]Value(nil), o.arr[:o.arrLen]...)
	}
	return nil
}

// applyDecorators is ApplyDecoratorsToElementDefinition, and with decClass
// ApplyDecoratorsToClassDefinition: each decorator, innermost first, is called
// with the value as the ones before it left it, and may replace it.
//
// extra collects the functions passed to addInitializer. inits collects what a
// field's or accessor's decorators return to transform the initial value; the
// outermost decorator's comes first.
func (rt *Runtime) applyDecorators(flags byte, key, value, decorators, extra, inits Value, privEnv *privScope) (Value, *ThrowError) {
	kind := flags & decKindMask
	list := rt.decoratorList(decorators)
	for i := len(list) - 2; i >= 0; i -= 2 {
		this, dec := list[i], list[i+1]
		if !rt.isCallable(dec) {
			return 0, rt.typeError("A decorator must be a function")
		}
		finished := false
		ctx := rt.decoratorContext(flags, key, extra, &finished, privEnv)
		arg := value
		switch kind {
		case decField:
			arg = mkundef()
		case decAccessor:
			pair := rt.objPtr(value)
			arg = rt.newPlainObject()
			ao := rt.objPtr(arg)
			ao.defineOwn("get", pair.arr[0], attrDefault)
			ao.defineOwn("set", pair.arr[1], attrDefault)
		}
		res, e := rt.callValue(dec, this, []Value{arg, ctx})
		finished = true
		if e != nil {
			return 0, e
		}
		if res.IsUndefined() {
			continue
		}
		prepend := func(f Value) {
			o := rt.objPtr(inits)
			o.arr = append([]Value{f}, o.arr[:o.arrLen]...)
			o.arrLen++
		}
		switch kind {
		case decField:
			if !rt.isCallable(res) {
				return 0, rt.typeError("A field decorator must return a function or undefined")
			}
			prepend(res)
		case decAccessor:
			if !res.IsObjectLike() {
				return 0, rt.typeError("An accessor decorator must return an object or undefined")
			}
			for j, name := range []string{"get", "set", "init"} {
				f, e := rt.getField(res, name)
				if e != nil {
					return 0, e
				}
				if f.IsUndefined() {
					continue
				}
				if !rt.isCallable(f) {
					return 0, rt.typeError("The '" + name + "' an accessor decorator returns must be a function")
				}
				if j < 2 {
					rt.objPtr(value).arr[j] = f
				} else {
					prepend(f)
				}
			}
		default:
			if !rt.isCallable(res) {
				return 0, rt.typeError("A " + decKindNames[kind] + " decorator must return a function or undefined")
			}
			value = res
		}
	}
	return value, nil
}

// decoratorContext builds the object a decorator gets as its second argument.
func (rt *Runtime) decoratorContext(flags byte, key, extra Value, finished *bool, privEnv *privScope) Value {
	kind := flags & decKindMask
	ctx := rt.newPlainObject()
	o := rt.objPtr(ctx)
	set := func(name string, v Value) { o.defineOwn(name, v, attrDefault) }
	set("kind", rt.internString(decKindNames[kind]))
	if kind == decClass {
		if key.IsString() && len(rt.strBytes(key)) == 0 {
			key = mkundef()
		}
		set("name", key)
	} else {
		private := flags&decPrivate != 0
		access := rt.newPlainObject()
		method := func(name string, length int, f nativeFunc) {
			fn := rt.newNativeFunc(name, length, f)
			rt.holdCaptures(fn, []Value{key})
			rt.objPtr(access).defineOwn(name, fn, attrDefault)
		}
		member := ""
		if private {
			member = rt.strGo(key)
		}
		if kind != decSetter {
			method("get", 1, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) {
				if private {
					return rt.getPrivate(arg(a, 0), member, privEnv)
				}
				return rt.getElement(arg(a, 0), key)
			})
		}
		if kind == decField || kind == decAccessor || kind == decSetter {
			method("set", 2, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) {
				if private {
					return mkundef(), rt.setPrivate(arg(a, 0), member, privEnv, arg(a, 1))
				}
				return mkundef(), rt.setElementOrThrow(arg(a, 0), key, arg(a, 1))
			})
		}
		method("has", 1, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) {
			has, e := rt.jsIn(key, arg(a, 0), privEnv)
			return mkbool(has), e
		})
		set("access", access)
		set("static", mkbool(flags&decStatic != 0))
		set("private", mkbool(private))
		if private {
			set("name", rt.newString(privDisplay(member)))
		} else {
			set("name", rt.toPropertyKeyValue(key))
		}
	}
	add := rt.newNativeFunc("addInitializer", 1, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) {
		if *finished {
			return mkundef(), rt.typeError("addInitializer was called after the decorator finished")
		}
		f := arg(a, 0)
		if !rt.isCallable(f) {
			return mkundef(), rt.typeError("addInitializer takes a function")
		}
		eo := rt.objPtr(extra)
		rt.arraySet(eo, eo.arrLen, f)
		return mkundef(), nil
	})
	rt.holdCaptures(add, []Value{extra})
	set("addInitializer", add)
	return ctx
}
