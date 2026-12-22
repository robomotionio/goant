package engine

import (
	"strconv"
)

// Function objects & the call machinery (ant src/ant.c function sections +
// engine.c call handling). A JS function is an object (T_FUNC) whose closure
// field references a [closure] (compiled func + captured upvalues).

// newFunction creates a callable function object from a compiled function and
// its captured upvalues.
func (rt *Runtime) newFunction(fn *svFunc, upvals []*upvalue) Value {
	oh, obj := rt.objects.alloc()
	obj.self = oh
	// Function-kind prototype chain (async/generator functions have their own).
	obj.proto = rt.functionProto
	switch {
	case fn.isAsync && fn.isGenerator && rt.asyncGeneratorFnProto != 0:
		obj.proto = rt.asyncGeneratorFnProto
	case fn.isAsync && rt.asyncFunctionProto != 0:
		obj.proto = rt.asyncFunctionProto
	case fn.isGenerator && rt.generatorFuncProto != 0:
		obj.proto = rt.generatorFuncProto
	}
	obj.shape = rt.newShape()
	obj.typeTag = TFunc
	obj.flags.extensible = true
	obj.flags.isCallable = true
	obj.realm = rt.realmIdx

	ch, cl := rt.closures.alloc()
	cl.fn = fn
	cl.upvalues = upvals
	obj.closure, obj.clPtr = ch, cl

	// .length and .name (non-enumerable, configurable) per spec.
	obj.defineOwn("length", mknum(float64(fn.fnLength)), attrConfigurable)
	obj.defineOwn("name", rt.internString(fn.name), attrConfigurable)

	fnVal := mkval(TFunc, uint64(oh))
	// Ordinary and generator functions carry a .prototype; arrow, async, and
	// concise methods / accessors do not (and methods/accessors have no
	// [[Construct]]).
	if !fn.isArrow && !fn.isAsync && !fn.isMethod {
		obj.flags.isConstructor = true
		protoParent := rt.objectProto
		if fn.isGenerator {
			protoParent = rt.genProto // generator instances' prototype chain
		}
		proto := rt.newObject(protoParent)
		if !fn.isGenerator {
			rt.objPtr(proto).defineOwn("constructor", fnVal, attrWritable|attrConfigurable)
		}
		// A class constructor's `prototype` is non-writable (and non-enumerable,
		// non-configurable); an ordinary function's is writable.
		var protoAttr uint8 = attrWritable
		if fn.isClassCtor {
			protoAttr = 0
		}
		obj.defineOwn("prototype", proto, protoAttr)
	} else if fn.isAsync && fn.isGenerator && rt.asyncGenProto != 0 {
		// An async generator function has its OWN .prototype (writable, not a
		// constructor) whose [[Prototype]] is %AsyncGeneratorPrototype% — mirroring a
		// sync generator, so `g.prototype`'s chain reaches %AsyncIteratorPrototype%.
		obj.defineOwn("prototype", rt.newObject(rt.asyncGenProto), attrWritable)
	} else if fn.isGenerator && fn.isMethod {
		// A sync generator method (concise `*m(){}`, no [[Construct]]) still has its
		// own writable, non-enumerable, non-configurable .prototype whose
		// [[Prototype]] is %GeneratorPrototype% — like a generator function, minus the
		// "constructor" back-reference.
		obj.defineOwn("prototype", rt.newObject(rt.genProto), attrWritable)
	}
	return fnVal
}

// legacyFunctionProperty answers `f.caller` and `f.arguments` for an ordinary
// non-strict function, the way browsers do: the function that called the
// innermost running activation of f, and the arguments of that activation, or
// null.
//
// The specification only says what may not be revealed. Every function inherits
// a caller and an arguments accessor that throw; these are asked for exactly
// when one of those is about to run, so a function has no properties of its own
// for them and reading anything else costs nothing. ok is false when the
// accessor should run after all — for strict functions, classes, methods,
// arrows, generators, async functions, built-ins and bound functions.
func (rt *Runtime) legacyFunctionProperty(accessor, fnVal Value, name string) (v Value, ok bool) {
	if name != "caller" && name != "arguments" {
		return 0, false
	}
	ao, fo := rt.objPtr(accessor), rt.objPtr(fnVal)
	if ao == nil || fo == nil || fo.clPtr == nil || accessor != rt.agent.realms[ao.realm].poison ||
		!hasLegacyProperties(fo.clPtr.fn) {
		return 0, false
	}
	rt.wantCallerChain()
	d := min(rt.frameDepth, len(rt.frames)-1)
	for ; d >= 1; d-- {
		if f := &rt.frames[d]; f.fn != nil && f.fnVal == fnVal {
			break
		}
	}
	if d < 1 {
		return mknull(), true // not running
	}
	if name == "arguments" {
		args := rt.frames[d].args
		a := rt.newObject(rt.objectProto)
		ao := rt.objPtr(a)
		for i, v := range args {
			ao.defineOwn(numberToString(float64(i)), v, attrDefault)
		}
		ao.defineOwn("length", mknum(float64(len(args))), attrWritable|attrConfigurable)
		ao.defineOwn("callee", fnVal, attrWritable|attrConfigurable)
		if rt.symIterator != 0 {
			if vals, ok := rt.objPtr(rt.arrayProto).getOwn("values"); ok {
				ao.defineOwnSymbol(rt.symIterator.handle(), vals, attrWritable|attrConfigurable)
			}
		}
		return a, true
	}
	for d--; d >= 1; d-- {
		f := &rt.frames[d]
		if f.fn == nil {
			break // a built-in made the call
		}
		if f.fnVal.IsUndefined() {
			continue // eval code, which is not a function: look at who ran it
		}
		if !hasLegacyProperties(f.fn) {
			break // strict code may not be found out this way
		}
		return f.fnVal, true
	}
	return mknull(), true
}

// hasLegacyProperties reports whether functions made from fn answer to
// legacyFunctionProperty.
func hasLegacyProperties(fn *svFunc) bool {
	return !fn.isStrict && !fn.isArrow && !fn.isAsync && !fn.isGenerator && !fn.isMethod && !fn.isClassCtor
}

// wantCallerChain has every call from here on publish its frame. A compiled call
// site calls a compiled function without telling the runtime (see jitcall.go),
// which leaves holes in the chain f.caller is read off; once a script has shown
// an interest, no more sites are filled and the ones that are get retired.
func (rt *Runtime) wantCallerChain() {
	if !rt.callerChain {
		rt.callerChain = true
		icEpochBump()
	}
}

// closureOf resolves a function Value to its backing closure.
func (rt *Runtime) closureOf(v Value) *closure {
	o := rt.objPtr(v)
	if o == nil || o.typeTag != TFunc {
		return nil
	}
	return o.clPtr
}

// nameMethodFromKey performs SetFunctionName on an anonymous method/accessor
// from an already-coerced property key (string or symbol): a symbol contributes
// "[description]", and an accessor takes a "get "/"set " prefix. The "name"
// property is non-writable, non-enumerable, configurable.
func (rt *Runtime) nameMethodFromKey(fn, k Value, prefix string) {
	o := rt.objPtr(fn)
	if o == nil || !o.flags.isCallable {
		return
	}
	var name string
	if k.IsSymbol() {
		if desc := rt.symbolDesc(k); !desc.IsUndefined() {
			name = "[" + rt.strGo(desc) + "]"
		}
	} else {
		name = rt.strGo(rt.toPropertyKeyValue(k)) // an index key arrives as a number
	}
	o.defineOwn("name", rt.newString(prefix+name), attrConfigurable)
}

// setMethodHome records a method's [[HomeObject]] when the method reads super
// outside a class scope. It is a no-op for every other function, so it is safe
// to call for every object-literal method definition.
func (rt *Runtime) setMethodHome(fnVal, home Value) {
	if cl := rt.closureOf(fnVal); cl != nil && cl.fn.usesSuper {
		cl.home = home
	}
}

// defineMethod installs a method or accessor on target, which is DEFINE_METHOD's
// whole body. rawFlags is the instruction's flags byte: bits 0-1 pick data
// method, getter or setter, bit 2 makes an accessor enumerable (an object
// literal's, not a class's) and bit 3 says the method is a shared private one
// that already has its [[HomeObject]].
//
// Private names go through the object's private table rather than its shape, and
// that is the arm that can throw: a non-extensible object refuses the addition,
// and installing the same private name twice is a TypeError rather than a
// redefinition.
func (rt *Runtime) defineMethod(name string, rawFlags byte, accFn, target Value, privEnv *privScope) *ThrowError {
	enumerable := rawFlags&4 != 0
	shared := rawFlags&8 != 0
	flags := rawFlags & 3
	if !shared {
		rt.setMethodHome(accFn, target) // [[HomeObject]] for a super-using method
	}
	if isPrivateKey(name) {
		o := rt.objPtr(target)
		if o == nil {
			return nil
		}
		if !o.flags.extensible {
			// PrivateMethodOrAccessorAdd, like PrivateFieldAdd, refuses a
			// non-extensible object.
			return rt.typeError("Cannot add private member " + privDisplay(name) + " to a non-extensible object")
		}
		ok := true
		switch flags {
		case 1:
			ok = o.definePrivateAccessor(name, privEnv, accFn, true)
		case 2:
			ok = o.definePrivateAccessor(name, privEnv, accFn, false)
		default:
			ok = o.definePrivateMethod(name, privEnv, accFn)
		}
		if !ok {
			return rt.typeError("Cannot install private method " + privDisplay(name) + " twice on the same object")
		}
		return nil
	}
	o := rt.objPtr(target)
	if o == nil {
		return nil
	}
	switch flags {
	case 0: // data method: non-enumerable, writable, configurable
		o.defineOwn(name, accFn, attrWritable|attrConfigurable)
	default: // accessor: 1=getter, 2=setter (merging with existing)
		g, s := mkundef(), mkundef()
		hg, hs := false, false
		if d := o.ownDescriptor(name); d.exists && d.isAccessor {
			g, s = d.getter, d.setter
			hg, hs = !d.getter.IsUndefined(), !d.setter.IsUndefined()
		}
		if flags == 1 {
			g, hg = accFn, true
		} else {
			s, hs = accFn, true
		}
		attrs := uint8(attrConfigurable) // class accessors are non-enumerable
		if enumerable {
			attrs |= attrEnumerable
		}
		o.defineAccessor(name, g, s, hg, hs, attrs)
	}
	return nil
}

// newNativeFunc creates a callable built-in function object.
func (rt *Runtime) newNativeFunc(name string, length int, fn nativeFunc) Value {
	oh, obj := rt.objects.alloc()
	obj.self = oh
	obj.proto = rt.functionProto
	obj.shape = rt.newShape()
	obj.typeTag = TFunc
	obj.flags.extensible = true
	obj.flags.isCallable = true
	obj.realm = rt.realmIdx
	obj.native = fn
	obj.defineOwn("length", mknum(float64(length)), attrConfigurable)
	obj.defineOwn("name", rt.internString(name), attrConfigurable)
	return mkval(TFunc, uint64(oh))
}

// construct implements the `new` operator: allocate an object whose prototype
// is the constructor's .prototype, run the constructor with it as `this`, and
// return the constructor's object result (if any) or the new object.
func (rt *Runtime) construct(fnVal Value, args []Value) (Value, *ThrowError) {
	return rt.constructWithTarget(fnVal, args, fnVal)
}

// derivedCtorReturn applies a derived class constructor's [[Construct]]
// result rule to a return value r, given the current `this` binding: an Object
// is returned as-is; undefined resolves to GetThisBinding (a ReferenceError if
// super() has not run); any other value is a TypeError.
func (rt *Runtime) derivedCtorReturn(r, thisBinding Value) (Value, *ThrowError) {
	// [[Construct]] makes these checks after it has removed the callee's context,
	// so the errors are the caller's: a different realm's when this frame is the
	// one a cross-realm call entered by.
	er := rt
	if rt.crossCaller != nil && rt.frameDepth == rt.crossDepth {
		er = rt.crossCaller
	}
	if r.IsObjectType() || r.Type() == TTypedArray {
		return r, nil
	}
	if !r.IsUndefined() {
		return mkundef(), er.typeError("Derived constructors may only return object or undefined")
	}
	if thisBinding.IsEmpty() {
		return mkundef(), er.referenceError("Must call super constructor in derived class before accessing 'this' or returning from derived constructor")
	}
	return thisBinding, nil
}

// boundArgsOf returns a fresh copy of a bound function's [[BoundArguments]]
// (stored as a JS array in slotBoundArgs).
func (rt *Runtime) boundArgsOf(o *object) []Value {
	ao := rt.objPtr(o.getSlot(slotBoundArgs))
	if ao == nil {
		return nil
	}
	out := make([]Value, ao.arrLen)
	for i := uint32(0); i < ao.arrLen; i++ {
		if int(i) < len(ao.arr) {
			out[i] = ao.arrAt(i)
		}
	}
	return out
}

// isConstructorValue reports whether v has a [[Construct]] internal method
// (IsConstructor). Ordinary function constructors, flagged native constructors,
// and proxies wrapping a constructor qualify; methods, arrows, generators,
// async functions, getters, and call-only natives do not.
func (rt *Runtime) isConstructorValue(v Value) bool {
	o := rt.objPtr(v)
	if o == nil || !o.flags.isCallable {
		return false
	}
	if o.proxy != nil {
		return rt.isConstructorValue(o.proxy.target)
	}
	if o.native != nil {
		return o.flags.isConstructor
	}
	if cl := rt.closures.get(o.closure); cl != nil {
		return !(cl.fn.isGenerator || cl.fn.isAsync || cl.fn.isArrow || cl.fn.isMethod)
	}
	return o.flags.isConstructor
}

// newTargetProto returns the [[Prototype]] to use for an object created by the
// current native constructor: new.target.prototype when constructing (so
// Reflect.construct(C, args, newTarget) / subclasses inherit correctly),
// otherwise the given intrinsic fallback.
func (rt *Runtime) newTargetProto(fallback Value) Value {
	if rt.pendingNewTarget.IsUndefined() {
		return fallback
	}
	// constructWithTarget already performed the single observable [[Get]] of
	// new.target.prototype and cached it; an object result is the instance's
	// prototype, anything else falls back to the intrinsic default of
	// new.target's realm.
	if rt.pendingNewTargetProto.IsObjectType() {
		return rt.pendingNewTargetProto
	}
	return rt.intrinsicInRealmOf(rt.pendingNewTarget, fallback)
}

// newTargetProtoE is GetPrototypeFromConstructor at the constructor's own
// OrdinaryCreateFromConstructor step: it surfaces the abrupt cached from the
// single ? Get(newTarget, "prototype") (a throwing getter is observed exactly
// once, in spec order after earlier argument checks), otherwise returns the
// resolved prototype or the intrinsic fallback.
func (rt *Runtime) newTargetProtoE(fallback Value) (Value, *ThrowError) {
	if rt.pendingNewTarget.IsUndefined() {
		return fallback, nil
	}
	if rt.pendingNewTargetProto == tEmpty {
		// Not read yet: see constructWithTarget.
		nt := rt.pendingNewTarget
		p, e := rt.getField(nt, "prototype")
		if e != nil {
			return mkundef(), e
		}
		if p.IsObjectType() {
			return p, nil
		}
		if e := rt.checkFunctionRealm(nt); e != nil {
			return mkundef(), e
		}
		return rt.intrinsicInRealmOf(nt, fallback), nil
	}
	if rt.pendingNewTargetProtoErr != nil {
		return mkundef(), rt.pendingNewTargetProtoErr
	}
	if rt.pendingNewTargetProto.IsObjectType() {
		return rt.pendingNewTargetProto, nil
	}
	// A constructor with no usable "prototype" falls back to the intrinsic --
	// but to the one belonging to new.target's realm, not to the realm running
	// the constructor. The two differ exactly when a script reaches across
	// realms, which is the only way to notice.
	return rt.intrinsicInRealmOf(rt.pendingNewTarget, fallback), nil
}

// intrinsicInRealmOf answers an intrinsic prototype as new.target's realm knows
// it: GetPrototypeFromConstructor's fallback is realm.[[Intrinsics]].[[<name>]],
// not the running constructor's own.
func (rt *Runtime) intrinsicInRealmOf(newTarget, fallback Value) Value {
	r := rt.functionRealm(newTarget)
	fo := rt.objPtr(fallback)
	if fo == nil {
		return fallback
	}
	idx := fo.getSlot(slotIntrinsicIndex)
	if idx.Type() != TNum || int(idx.Number()) >= len(r.intrinsicProtos) {
		return fallback
	}
	return r.intrinsicProtos[int(idx.Number())]
}

// functionRealm is GetFunctionRealm for a value whose Proxies are known not to
// be revoked: the realm of the function under any bound functions and Proxies.
// checkFunctionRealm is the half that throws.
func (rt *Runtime) functionRealm(v Value) *Runtime {
	for i := 0; i < maxProtoChainDepth; i++ {
		o := rt.objPtr(v)
		if o == nil {
			return rt
		}
		if o.proxy != nil {
			v = o.proxy.target
			continue
		}
		if !o.flags.isCallable {
			return rt
		}
		if bt := o.getSlot(slotTargetFunc); bt.IsObjectLike() {
			v = bt
			continue
		}
		return rt.agent.realms[o.realm]
	}
	return rt
}

// callCrossRealm calls a function that belongs to another realm of this agent.
//
// PrepareForOrdinaryCall makes the callee's realm the running one, and here the
// running realm IS the *Runtime a frame executes on, so the call is handed to
// the callee's. This is the only place a call changes realm; everything that
// calls a function without going through callValue has to rule the case out
// first (jitResolveCallee, and the interpreter's tail call).
func (rt *Runtime) callCrossRealm(realm uint32, fnVal, thisVal Value, args []Value) (v Value, e *ThrowError) {
	// Each realm counts its own frames, so the bound on the Go stack is the sum.
	depth := 0
	rt.forEachRealm(func(r *Runtime) { depth += r.frameDepth })
	if depth > maxFrameDepth {
		return mkundef(), rt.rangeError("Maximum call stack size exceeded")
	}
	r := rt.agent.realms[realm]
	rt.inRealm(r, func() { v, e = r.callValue(fnVal, thisVal, args) })
	return v, e
}

// callFromConstructor makes an ordinary call on behalf of a built-in constructor
// that is still running.
//
// new.target is handed over in a field rather than as an argument, and the
// built-in reads it whenever its algorithm gets to it, so it is still set while
// an earlier step calls out to JavaScript — a valueOf, an iterator, a getter.
// That callee was not invoked with new and must not think so; and an
// interpreted one would consume the field, leaving the constructor to conclude
// that it was not either.
func (rt *Runtime) callFromConstructor(fnVal, thisVal Value, args []Value) (Value, *ThrowError) {
	nt, ntProto, ntErr := rt.pendingNewTarget, rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr
	rt.pendingNewTarget = mkundef()
	v, e := rt.callValue(fnVal, thisVal, args)
	rt.pendingNewTarget, rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr = nt, ntProto, ntErr
	return v, e
}

// inRealm runs f with r as the running realm, on behalf of code running in rt.
//
// Most of what a Runtime holds is either the realm's own or is found by the
// collector in whichever realm it was left: each realm keeps its own frame
// chain, and markRoots walks them all. What has to cross is what the callee
// reads about its caller. new.target is handed over in these fields rather than
// as an argument, and a built-in on rt's stack holds values nobody has
// published, so it must hold off a collection started by r just as it does one
// started by rt.
func (rt *Runtime) inRealm(r *Runtime, f func()) {
	if r == rt {
		f()
		return
	}
	nt, ntProto, ntErr := r.pendingNewTarget, r.pendingNewTargetProto, r.pendingNewTargetProtoErr
	native, strict := r.nativeDepth, r.frameStrict
	caller, callerDepth := r.crossCaller, r.crossDepth
	defer func() {
		r.crossCaller, r.crossDepth = caller, callerDepth
		r.pendingNewTarget, r.pendingNewTargetProto, r.pendingNewTargetProtoErr = nt, ntProto, ntErr
		r.nativeDepth, r.frameStrict = native, strict
	}()
	r.pendingNewTarget = rt.pendingNewTarget
	r.pendingNewTargetProto, r.pendingNewTargetProtoErr = rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr
	r.constructCall, rt.constructCall = rt.constructCall, false
	r.nativeDepth += rt.nativeDepth
	r.crossCaller, r.crossDepth = rt, r.frameDepth+1
	r.frameStrict = rt.frameStrict
	f()
}

// constructing reports whether the current native builtin was invoked via
// [[Construct]] (new.target is set). Native constructors read this first thing
// to enforce "requires 'new'", since a method call like global.ArrayBuffer(n)
// still passes an object `this`.
func (rt *Runtime) constructing() bool {
	return !rt.pendingNewTarget.IsUndefined()
}

// constructWithTarget implements [[Construct]] with an explicit new.target: the
// new object's prototype comes from newTarget.prototype, and new.target inside
// the constructor is newTarget (Reflect.construct's third argument).
func (rt *Runtime) constructWithTarget(fnVal Value, args []Value, newTarget Value) (Value, *ThrowError) {
	o := rt.objPtr(fnVal)
	if o == nil || !o.flags.isCallable {
		return mkundef(), rt.typeError("value is not a constructor")
	}
	if o.proxy != nil {
		nt := newTarget
		if nt == 0 {
			nt = fnVal
		}
		return rt.proxyConstruct(o.proxy, args, nt)
	}
	// A bound function forwards [[Construct]] to its [[BoundTargetFunction]] with
	// [[BoundArguments]] prepended; when new.target is the bound function itself
	// it is replaced by the target (BoundFunctionCreate's [[Construct]]).
	if o.native != nil && o.flags.isConstructor {
		if bt := o.getSlot(slotTargetFunc); bt.IsObjectType() {
			full := append(rt.boundArgsOf(o), args...)
			nt := newTarget
			if nt == 0 || nt == fnVal {
				nt = bt
			}
			return rt.constructWithTarget(bt, full, nt)
		}
	}
	if cl := rt.closures.get(o.closure); cl != nil && (cl.fn.isGenerator || cl.fn.isAsync || cl.fn.isArrow || cl.fn.isMethod) {
		nm := cl.fn.name
		if nm == "" {
			nm = "Function"
		}
		return mkundef(), rt.typeError(nm + " is not a constructor")
	}
	// A native function has [[Construct]] only if flagged a constructor; built-in
	// methods, getters, Symbol/BigInt, %TypedArray%, etc. are call-only.
	if o.native != nil && !o.flags.isConstructor {
		nm := "value"
		if nv, ok := o.getOwn("name"); ok && nv.IsString() {
			if s := rt.strGo(nv); s != "" {
				nm = s
			}
		}
		return mkundef(), rt.typeError(nm + " is not a constructor")
	}
	if newTarget == 0 {
		newTarget = fnVal
	}
	// new.target (Reflect.construct's third argument) must itself be a constructor.
	if !rt.isConstructorValue(newTarget) {
		return mkundef(), rt.typeError("new.target is not a constructor")
	}
	// GetPrototypeFromConstructor performs a single observable ? Get(newTarget,
	// "prototype"). We read it once here to pre-create `this`, caching both the
	// value and any abrupt; a native constructor surfaces the abrupt when it
	// calls newTargetProtoE at its own OrdinaryCreateFromConstructor step, so a
	// throwing getter is observed exactly once and in spec order (after any
	// earlier argument validation).
	//
	// Except by the constructors that have something to do first which running a
	// getter could interfere with, or which may fail without having run it: they
	// are flagged, and newTargetProtoE does the reading for them.
	// A derived constructor creates no object, and so reads nothing: that is its
	// parent's step.
	proto, perr := tEmpty, (*ThrowError)(nil)
	if cl := o.clPtr; !o.flags.lateNewTargetProto && (cl == nil || !cl.fn.isDerivedCtor) {
		var p Value
		p, perr = rt.getField(newTarget, "prototype")
		proto = mknull()
		if perr == nil && p.IsObjectType() {
			proto = p
		}
		if perr != nil && o.native == nil {
			return mkundef(), perr
		}
	}
	// OrdinaryCreateFromConstructor: an ordinary [[Construct]] whose
	// newTarget.prototype is not an object (`F.prototype = 1`) gives the instance
	// %Object.prototype%, not a null prototype. (pendingNewTargetProto keeps the raw
	// result so a native constructor still falls back to its own intrinsic default.)
	thisProto := proto
	if proto == tEmpty {
		thisProto = rt.objectProto // a placeholder: these make their own object
	} else if !thisProto.IsObjectType() {
		// GetPrototypeFromConstructor falls back to the constructor's realm's
		// intrinsic — and GetFunctionRealm throws for a revoked Proxy.
		if rerr := rt.checkFunctionRealm(newTarget); rerr != nil {
			return mkundef(), rerr
		}
		// A built-in constructor's default is its own prototype, which is what its
		// "prototype" property holds: those are all non-writable.
		fallback := rt.objectProto
		if o.native != nil {
			if p, ok := o.getOwn("prototype"); ok && p.IsObjectType() {
				fallback = p
			}
		}
		thisProto = rt.intrinsicInRealmOf(newTarget, fallback)
	}
	thisObj := rt.newObject(thisProto)
	rt.pendingNewTarget = newTarget
	savedNTProto, savedNTErr := rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr
	rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr = proto, perr
	// The constructor body is an ordinary function call, and a compiled one
	// reaches machine code the same way any other call does. Without this, `new`
	// was the one call shape that always took the general path: DeltaBlue spent
	// 21% of its run inside this line, in callValue's dispatch and the
	// interpreted frame under it, for constructors whose bodies were already
	// compiled.
	//
	// It cannot observe new.target, which is what makes the shortcut sound rather
	// than merely fast. new.target compiles to SPECIAL_OBJ, that opcode has no
	// template, so a function mentioning it never compiles — and everything this
	// skips between here and the body is about binding it. A decline puts back
	// what the general path is about to read, pendingNewTarget included.
	ret, e, ok := rt.jitCallCompiled(fnVal, thisObj, args)
	if !ok {
		rt.constructCall = true
		ret, e = rt.callValue(fnVal, thisObj, args)
	}
	rt.pendingNewTarget = mkundef()
	rt.pendingNewTargetProto, rt.pendingNewTargetProtoErr = savedNTProto, savedNTErr
	if e != nil {
		return mkundef(), e
	}
	if ret.IsObjectType() || ret.Type() == TTypedArray {
		return ret, nil
	}
	return thisObj, nil
}

// checkFunctionRealm performs the observable part of GetFunctionRealm(obj):
// walking bound functions and proxies to the function underneath, and throwing
// a TypeError when a Proxy on that path has been revoked.
func (rt *Runtime) checkFunctionRealm(v Value) *ThrowError {
	for i := 0; i < maxProtoChainDepth; i++ {
		o := rt.objPtr(v)
		if o == nil {
			return nil
		}
		if o.proxy != nil {
			if o.proxy.revoked {
				return rt.typeError("Cannot get the realm of a revoked Proxy")
			}
			v = o.proxy.target
			continue
		}
		if bt := o.getSlot(slotTargetFunc); bt.IsObjectLike() {
			v = bt
			continue
		}
		return nil
	}
	return nil
}

// isCallable reports whether v can be called.
func (rt *Runtime) isCallable(v Value) bool {
	t := v.Type()
	if t == TFunc || t == TCFunc {
		return true
	}
	if o := rt.objPtr(v); o != nil {
		return o.flags.isCallable
	}
	return false
}

// notCallable reports a call on something that is not a function, saying what
// the something was.
//
// The call opcodes do not carry the callee's name — a method call has already
// popped the property off the stack by the time it fails — so the value itself
// is what there is to describe. It is worth describing: "undefined is not a
// function" is a missing import or a typo'd property, "an object is not a
// function" is a namespace where a function was expected, and the bare "value is
// not a function" this used to say distinguished neither.
func (rt *Runtime) notCallable(v Value) *ThrowError {
	return rt.typeError(rt.describeValue(v) + " is not a function")
}

// describeValue renders a value briefly enough for an error message: what it is
// rather than what it contains.
func (rt *Runtime) describeValue(v Value) string {
	switch v.Type() {
	case TUndef:
		return "undefined"
	case TNull:
		return "null"
	case TBool, TNum:
		s, err := rt.toStringValue(v)
		if err != nil {
			return "a " + rt.typeofString(v)
		}
		return rt.strGo(s)
	case TStr:
		s := rt.strGo(v)
		if len(s) > 24 {
			s = s[:24] + "…"
		}
		return "the string " + strconv.Quote(s)
	case TSymbol:
		return "a symbol"
	case TBigInt:
		return "a bigint"
	}
	if o := rt.objPtr(v); o != nil {
		if rt.isArrayValue(v) {
			return "an array"
		}
		if o.brandID() == brandError {
			return "an error"
		}
	}
	return "an object"
}

// callValue invokes a callable with the given this-binding and arguments
// (ant sv_call_native / the interpreter call path).
func (rt *Runtime) callValue(fnVal, thisVal Value, args []Value) (Value, *ThrowError) {
	o := rt.objPtr(fnVal)
	if o == nil || !o.flags.isCallable {
		return mkundef(), rt.notCallable(fnVal)
	}
	if o.proxy != nil {
		return rt.proxyApply(o.proxy, thisVal, args)
	}
	if o.realm != rt.realmIdx {
		return rt.callCrossRealm(o.realm, fnVal, thisVal, args)
	}
	if !rt.pendingNewTarget.IsUndefined() {
		if !rt.constructCall {
			return rt.callFromConstructor(fnVal, thisVal, args)
		}
		rt.constructCall = false
	}
	if o.native != nil {
		rt.frameDepth++
		if rt.frameDepth > maxFrameDepth {
			rt.frameDepth--
			return mkundef(), rt.rangeError("Maximum call stack size exceeded")
		}
		// A built-in is an ordinary Go function holding values in ordinary Go
		// locals, which nothing publishes and no collector can walk. Counting
		// them is what keeps a collection from running underneath one — the
		// alternative being to root every intermediate in every built-in in
		// the engine. See collect.go.
		rt.claimNonJSFrame()
		rt.nativeDepth++
		// The arguments were popped off the caller's operand stack into this
		// slice, so while the built-in runs they are rooted only here. A
		// built-in that calls back into the interpreter reaches a safepoint.
		v, e := o.native(rt, thisVal, args)
		rt.nativeDepth--
		rt.frameDepth--
		return v, e
	}
	cl := o.clPtr
	if cl == nil {
		return mkundef(), rt.notCallable(fnVal)
	}
	if cl.fn.isGenerator {
		return rt.newGenerator(cl.fn, cl, fnVal, thisVal, args)
	}
	if cl.fn.isAsync {
		return rt.runAsync(cl.fn, cl, fnVal, thisVal, args), nil
	}
	return rt.runFrame(cl.fn, cl, fnVal, thisVal, args)
}
