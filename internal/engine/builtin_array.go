package engine

// Array constructor + Array.prototype (ant builtin_array). Core mutators and
// iteration methods; the ".generic" (array-like via .call) forms work because
// element access goes through length + getElement.

import (
	"math"
	"sort"
)

// relativeIndex resolves a relative-index argument against length n (ES
// ToIntegerOrInfinity + clamp): negatives count from the end, results clamp to
// [0, n]. A missing/undefined argument yields 0.
func (rt *Runtime) relativeIndex(v Value, n int) int {
	if v.IsUndefined() {
		return 0
	}
	d, _ := rt.toNumber(v)
	if math.IsNaN(d) {
		return 0
	}
	k := int(d)
	if k < 0 {
		k += n
		if k < 0 {
			k = 0
		}
	} else if k > n {
		k = n
	}
	return k
}

// toIntegerOrInfinity implements ToIntegerOrInfinity(value): NaN → 0, ±Infinity
// preserved, otherwise truncated toward zero, propagating an abrupt ToNumber.
func (rt *Runtime) toIntegerOrInfinity(v Value) (float64, *ThrowError) {
	n, e := rt.toNumber(v)
	if e != nil {
		return 0, e
	}
	if math.IsNaN(n) {
		return 0, nil
	}
	if math.IsInf(n, 0) {
		return n, nil
	}
	return math.Trunc(n), nil
}

// relativeIndexE clamps a relative index argument to [0, n] with the spec's
// negative-from-end / overflow handling, propagating abrupt coercions.
func (rt *Runtime) relativeIndexE(v Value, n int) (int, *ThrowError) {
	if v.IsUndefined() {
		return 0, nil
	}
	d, e := rt.toIntegerOrInfinity(v)
	if e != nil {
		return 0, e
	}
	// The clamping happens in float64, before any conversion to int. Converting
	// first is what a straight reading of the spec suggests, but Go leaves
	// int(d) undefined when d does not fit, and on amd64 a huge positive like
	// 1e100 lands on the minimum int — which then reads as a large NEGATIVE
	// index. `[1,2,3,4,5,6,7].splice(1e100)` emptied the array instead of
	// removing nothing. Every method taking a relative index shares this.
	//
	// ±Infinity is handled by the same comparisons; it is called out separately
	// only because the spec does.
	if d < 0 {
		if d+float64(n) <= 0 { // includes -Infinity
			return 0, nil
		}
		return int(d) + n, nil // |d| < n, so the conversion is in range
	}
	if d >= float64(n) { // includes +Infinity
		return n, nil
	}
	return int(d), nil // 0 < d < n
}

// sortCompare implements SortCompare: undefined sorts to the end; otherwise a
// comparator's result is ToNumber'd (NaN -> 0), or the default ToString ordering
// is used. Returns <0, 0, or >0 and propagates an abrupt comparator/ToString.
func (rt *Runtime) sortCompare(x, y, cmp Value) (int, *ThrowError) {
	xu, yu := x.IsUndefined(), y.IsUndefined()
	if xu && yu {
		return 0, nil
	}
	if xu {
		return 1, nil
	}
	if yu {
		return -1, nil
	}
	if !cmp.IsUndefined() {
		r, e := rt.callValue(cmp, mkundef(), []Value{x, y})
		if e != nil {
			return 0, e
		}
		nv, e := rt.toNumber(r)
		if e != nil {
			return 0, e
		}
		if math.IsNaN(nv) {
			return 0, nil
		}
		if nv < 0 {
			return -1, nil
		}
		if nv > 0 {
			return 1, nil
		}
		return 0, nil
	}
	sx, e := rt.toStringValue(x)
	if e != nil {
		return 0, e
	}
	sy, e := rt.toStringValue(y)
	if e != nil {
		return 0, e
	}
	return compareStrings(rt.strBytes(sx), rt.strBytes(sy)), nil
}

// sortValues sorts a slice in place with JS Array.prototype.sort semantics
// (undefined last; comparator or default ToString ordering).
func (rt *Runtime) sortValues(vs []Value, cmp Value) *ThrowError {
	if !cmp.IsUndefined() && !rt.isCallable(cmp) {
		return rt.typeError("The comparison function must be either a function or undefined")
	}
	var sortErr *ThrowError
	sort.SliceStable(vs, func(i, j int) bool {
		if sortErr != nil {
			return false
		}
		a, b := vs[i], vs[j]
		if a.IsUndefined() {
			return false
		}
		if b.IsUndefined() {
			return true
		}
		if rt.isCallable(cmp) {
			r, e := rt.callValue(cmp, mkundef(), []Value{a, b})
			if e != nil {
				sortErr = e
				return false
			}
			nv, _ := rt.toNumberPrimitive(r)
			return nv < 0
		}
		sa, _ := rt.toStringValue(a)
		sb, _ := rt.toStringValue(b)
		return compareStrings(rt.strBytes(sa), rt.strBytes(sb)) < 0
	})
	return sortErr
}

// arraySpeciesCreate implements ArraySpeciesCreate: the result of an array
// method uses this.constructor[Symbol.species] as its constructor when present,
// otherwise a plain Array.
// arrayFromCtor creates the result for Array.of/from: when called as a static on
// a subclass constructor (`this`), it constructs via that constructor; otherwise
// a plain Array. Lets `class C extends Array {}` inherit species-correct statics.
// arrayFromAsync implements Array.fromAsync(asyncItems, mapfn, thisArg): an async
// function that Awaits each element — from an async iterator, a sync iterator
// (wrapped), or an array-like — before adding it, returning a promise of the
// resulting array. All work is driven through promise continuations since a
// native cannot suspend on await.
func (rt *Runtime) arrayFromAsync(C, asyncItems, mapfn, thisArg Value) Value {
	resultP, resolveCap, rejectCap, _ := rt.newPromiseCapability(rt.promiseCtor)
	// Everything below runs between promise reactions, held only by Go
	// closures — including the promise this returns. Roots them until it
	// settles; both exits go through resolve/reject. See beginDriver.
	drv := rt.beginDriver(resultP, resolveCap, rejectCap, C, asyncItems, mapfn, thisArg)
	resolve := func(v Value) {
		rt.endDriver(drv)
		rt.callValue(resolveCap, mkundef(), []Value{v})
	}
	reject := func(v Value) {
		rt.endDriver(drv)
		rt.callValue(rejectCap, mkundef(), []Value{v})
	}

	mapping := false
	if !mapfn.IsUndefined() {
		if !rt.isCallable(mapfn) {
			reject(rt.typeError("Array.fromAsync mapper is not a function").Value)
			return resultP
		}
		mapping = true
	}

	// await runs onF(value) once `value` fulfills and onR(reason) if it rejects,
	// implementing the Await of the async function body via PromiseResolve/then.
	await := func(value Value, onF, onR func(Value)) {
		p := rt.resolvedPromise(value)
		fF := rt.newNativeFunc("", 1, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) { onF(arg(a, 0)); return mkundef(), nil })
		fR := rt.newNativeFunc("", 1, func(rt *Runtime, _ Value, a []Value) (Value, *ThrowError) { onR(arg(a, 0)); return mkundef(), nil })
		rt.promiseThen(fF, fR, rt.objPtr(p))
	}

	// Resolve the iterator: @@asyncIterator, else @@iterator wrapped as async.
	var iter Value
	hasIter := false
	if !asyncItems.IsNullish() {
		asyncM := mkundef()
		if rt.symAsyncIterator != 0 {
			m, e := rt.getElement(asyncItems, rt.symAsyncIterator)
			if e != nil {
				reject(e.Value)
				return resultP
			}
			asyncM = m
		}
		if !asyncM.IsNullish() {
			if !rt.isCallable(asyncM) {
				reject(rt.typeError("[Symbol.asyncIterator] is not a function").Value)
				return resultP
			}
			it, e := rt.callValue(asyncM, asyncItems, nil)
			if e != nil {
				reject(e.Value)
				return resultP
			}
			if !it.IsObjectType() {
				reject(rt.typeError("[Symbol.asyncIterator]() returned a non-object").Value)
				return resultP
			}
			iter, hasIter = it, true
		} else {
			syncM := mkundef()
			if rt.symIterator != 0 {
				m, e := rt.getElement(asyncItems, rt.symIterator)
				if e != nil {
					reject(e.Value)
					return resultP
				}
				syncM = m
			}
			if !syncM.IsNullish() {
				if !rt.isCallable(syncM) {
					reject(rt.typeError("[Symbol.iterator] is not a function").Value)
					return resultP
				}
				syncIt, e := rt.callValue(syncM, asyncItems, nil)
				if e != nil {
					reject(e.Value)
					return resultP
				}
				if !syncIt.IsObjectType() {
					reject(rt.typeError("[Symbol.iterator]() returned a non-object").Value)
					return resultP
				}
				w, we := rt.createAsyncFromSyncIterator(syncIt)
				if we != nil {
					reject(we.Value)
					return resultP
				}
				iter, hasIter = w, true
			}
		}
	}

	if hasIter {
		nextMethod, e := rt.getField(iter, "next")
		if e != nil {
			reject(e.Value)
			return resultP
		}
		*drv = append(*drv, iter, nextMethod)
		var A Value
		if rt.isCallable(C) {
			a, e := rt.construct(C, nil)
			if e != nil {
				reject(e.Value)
				return resultP
			}
			A = a
		} else {
			A = rt.newArray()
		}
		*drv = append(*drv, A)
		// closeReject performs AsyncIteratorClose(iter, throw) then rejects with the
		// original reason (the iterator's return result/error is discarded).
		closeReject := func(reason Value) {
			rf, e := rt.getField(iter, "return")
			if e != nil || !rt.isCallable(rf) {
				reject(reason)
				return
			}
			rres, ce := rt.callValue(rf, iter, nil)
			if ce != nil {
				reject(reason)
				return
			}
			await(rres, func(_ Value) { reject(reason) }, func(_ Value) { reject(reason) })
		}
		var step func(k int)
		step = func(k int) {
			nextResult, e := rt.callValue(nextMethod, iter, nil)
			if e != nil {
				reject(e.Value)
				return
			}
			await(nextResult, func(res Value) {
				if !res.IsObjectType() {
					reject(rt.typeError("iterator result is not an object").Value)
					return
				}
				doneV, e := rt.getField(res, "done")
				if e != nil {
					reject(e.Value)
					return
				}
				if rt.toBoolean(doneV) {
					if ok, se := rt.setFieldR(A, "length", mknum(float64(k))); se != nil {
						reject(se.Value)
					} else if !ok {
						reject(rt.typeError("Array.fromAsync: cannot set length").Value)
					} else {
						resolve(A)
					}
					return
				}
				val, e := rt.getField(res, "value")
				if e != nil {
					reject(e.Value)
					return
				}
				add := func(mapped Value) {
					if e := rt.createDataProperty(A, mknum(float64(k)), mapped); e != nil {
						closeReject(e.Value)
						return
					}
					step(k + 1)
				}
				if mapping {
					mv, e := rt.callValue(mapfn, thisArg, []Value{val, mknum(float64(k))})
					if e != nil {
						closeReject(e.Value)
						return
					}
					await(mv, add, closeReject)
				} else {
					add(val)
				}
			}, reject)
		}
		step(0)
		return resultP
	}

	// Array-like path: ToObject, then Await each element in [0, len).
	arrayLike := asyncItems
	if !arrayLike.IsObjectType() {
		o, e := rt.toObjectValue(arrayLike)
		if e != nil {
			reject(e.Value)
			return resultP
		}
		arrayLike = o
	}
	n, e := rt.lengthOf(arrayLike)
	if e != nil {
		reject(e.Value)
		return resultP
	}
	var A Value
	if rt.isCallable(C) {
		a, e := rt.construct(C, []Value{mknum(float64(n))})
		if e != nil {
			reject(e.Value)
			return resultP
		}
		A = a
	} else {
		a, e := rt.arrayCreate(n) // ArrayCreate(len): RangeError when len > 2^32-1
		if e != nil {
			reject(e.Value)
			return resultP
		}
		A = a
	}
	*drv = append(*drv, A, arrayLike)
	var stepAL func(k int)
	stepAL = func(k int) {
		if k >= n {
			if ok, se := rt.setFieldR(A, "length", mknum(float64(n))); se != nil {
				reject(se.Value)
			} else if !ok {
				reject(rt.typeError("Array.fromAsync: cannot set length").Value)
			} else {
				resolve(A)
			}
			return
		}
		kValue, e := rt.getElement(arrayLike, mknum(float64(k)))
		if e != nil {
			reject(e.Value)
			return
		}
		await(kValue, func(awaited Value) {
			add := func(mapped Value) {
				if e := rt.createDataProperty(A, mknum(float64(k)), mapped); e != nil {
					reject(e.Value)
					return
				}
				stepAL(k + 1)
			}
			if mapping {
				mv, e := rt.callValue(mapfn, thisArg, []Value{awaited, mknum(float64(k))})
				if e != nil {
					reject(e.Value)
					return
				}
				await(mv, add, reject)
			} else {
				add(awaited)
			}
		}, reject)
	}
	stepAL(0)
	return resultP
}

func (rt *Runtime) arrayFromCtor(this Value, length int) (Value, *ThrowError) {
	// ArrayCreate is used unless `this` is a CONSTRUCTOR: an ordinary callable
	// (Array.of.call(Math.cos)) is not one, and Construct on it would throw.
	if rt.isConstructorValue(this) {
		v, e := rt.construct(this, []Value{mknum(float64(length))})
		if e != nil {
			return mkundef(), e
		}
		return v, nil
	}
	return rt.newArray(), nil
}

// arrayCreate implements ArrayCreate(length): a fresh array of the given length,
// throwing RangeError when length exceeds the 2^32-1 array-length ceiling. The
// length is tracked without materializing holes (sparse), so a large length is
// cheap.
func (rt *Runtime) arrayCreate(length int) (Value, *ThrowError) {
	if length < 0 || length > 0xFFFFFFFF {
		return mkundef(), rt.rangeError("Invalid array length")
	}
	a := rt.newArray()
	rt.objPtr(a).arrLen = uint32(length)
	return a, nil
}

// setElementOrThrow performs Set(O, key, v, true): a TypeError when the write is
// refused (a non-writable data property, a setter-less accessor, or an add to a
// non-extensible object). The array mutators Set elements with throw=true.
func (rt *Runtime) setElementOrThrow(obj, key, v Value) *ThrowError {
	ok, e := rt.setElementR(obj, key, v)
	if e != nil {
		return e
	}
	if !ok {
		return rt.typeError("Cannot assign to read only property '" + numberToString(key.Number()) + "'")
	}
	return nil
}

// deleteElementOrThrow performs DeletePropertyOrThrow(O, key).
func (rt *Runtime) deleteElementOrThrow(obj, key Value) *ThrowError {
	ok, e := rt.deleteElement(obj, key)
	if e != nil {
		return e
	}
	if !ok {
		return rt.typeError("Cannot delete property '" + numberToString(key.Number()) + "'")
	}
	return nil
}

// setLengthOrThrow performs Set(O, "length", n, true): a TypeError if the length
// is not writable. The array mutators always Set length with throw=true.
func (rt *Runtime) setLengthOrThrow(obj Value, n float64) *ThrowError {
	ok, e := rt.setFieldR(obj, "length", mknum(n))
	if e != nil {
		return e
	}
	if !ok {
		return rt.typeError("Cannot assign to read only property 'length'")
	}
	return nil
}

// arrayRejectsGrowth reports whether adding a new index to obj is rejected (a
// non-extensible or non-writable-length array); the growing mutators throw
// up-front rather than partially mutating.
func (rt *Runtime) arrayRejectsGrowth(obj Value) bool {
	if obj.Type() != TArr {
		return false
	}
	o := rt.objPtr(obj)
	return o != nil && (!o.flags.extensible || o.flags.arrLenNonWritable)
}

func (rt *Runtime) arraySpeciesCreate(this Value, length int) (Value, *ThrowError) {
	// ArraySpeciesCreate (23.1.3.1): a non-array uses ArrayCreate(length); otherwise
	// read constructor and its @@species (both via [[Get]], so a Proxy observes
	// them). A non-undefined, non-constructor species is a TypeError.
	if !rt.isArrayValue(this) {
		return rt.arrayCreate(length)
	}
	ctor, e := rt.getField(this, "constructor")
	if e != nil {
		return mkundef(), e
	}
	// Another realm's %Array% is not a request for one of its arrays: the result
	// belongs to the realm of the method that is running.
	if rt.isConstructorValue(ctor) {
		if e := rt.checkFunctionRealm(ctor); e != nil {
			return mkundef(), e
		}
		if r := rt.functionRealm(ctor); r != rt && ctor == r.arrayCtor {
			ctor = mkundef()
		}
	}
	if ctor.IsObjectType() && rt.symSpecies != 0 {
		// C is replaced by Get(C, @@species): undefined/null species -> default array.
		sp, e := rt.getElement(ctor, rt.symSpecies)
		if e != nil {
			return mkundef(), e
		}
		ctor = sp
		if ctor.IsNull() {
			ctor = mkundef()
		}
	}
	if ctor.IsUndefined() {
		return rt.arrayCreate(length)
	}
	if !rt.isConstructorValue(ctor) {
		return mkundef(), rt.typeError("Array species constructor is not a constructor")
	}
	return rt.construct(ctor, []Value{mknum(float64(length))})
}

func (rt *Runtime) initArrayBuiltin() {
	proto := rt.objPtr(rt.arrayProto)

	// Mutators are generic: they read length + elements through the ordinary
	// property protocol, so they work on arrays and array-like objects alike.
	rt.defMethod(proto, "push", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		if float64(n)+float64(len(args)) > 9007199254740991 {
			return mkundef(), rt.typeError("Pushing past the maximum array length")
		}
		if len(args) > 0 && rt.arrayRejectsGrowth(obj) {
			return mkundef(), rt.typeError("Cannot add property " + numberToString(float64(n)) + ", object is not extensible")
		}
		for _, a := range args {
			if e := rt.setElementOrThrow(obj, mknum(float64(n)), a); e != nil {
				return mkundef(), e
			}
			n++
		}
		if e := rt.setLengthOrThrow(obj, float64(n)); e != nil {
			return mkundef(), e
		}
		return mknum(float64(n)), nil
	})
	rt.defMethod(proto, "pop", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		// A locked (non-writable) array length rejects the shrink up-front, before
		// any element is deleted.
		if o := rt.objPtr(obj); o != nil && obj.Type() == TArr && o.flags.arrLenNonWritable {
			return mkundef(), rt.typeError("Cannot assign to read only property 'length'")
		}
		if n == 0 {
			return mkundef(), rt.setLengthOrThrow(obj, 0)
		}
		v, e := rt.getElement(obj, mknum(float64(n-1)))
		if e != nil {
			return mkundef(), e
		}
		if e := rt.deleteElementOrThrow(obj, mknum(float64(n-1))); e != nil {
			return mkundef(), e
		}
		if e := rt.setLengthOrThrow(obj, float64(n-1)); e != nil {
			return mkundef(), e
		}
		return v, nil
	})
	rt.defMethod(proto, "shift", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		if o := rt.objPtr(obj); o != nil && obj.Type() == TArr && o.flags.arrLenNonWritable {
			return mkundef(), rt.typeError("Cannot assign to read only property 'length'")
		}
		if n == 0 {
			return mkundef(), rt.setLengthOrThrow(obj, 0)
		}
		first, e := rt.getElement(obj, mknum(0))
		if e != nil {
			return mkundef(), e
		}
		// 23.1.3.27: shift each element down one; a hole propagates as a Delete of
		// the destination rather than an overwrite.
		for k := 1; k < n; k++ {
			from := mknum(float64(k))
			to := mknum(float64(k - 1))
			present, e := rt.hasElemE(obj, k)
			if e != nil {
				return mkundef(), e
			}
			if present {
				v, e := rt.getElement(obj, from)
				if e != nil {
					return mkundef(), e
				}
				if e := rt.setElementOrThrow(obj, to, v); e != nil {
					return mkundef(), e
				}
			} else {
				if e := rt.deleteElementOrThrow(obj, to); e != nil {
					return mkundef(), e
				}
			}
		}
		if e := rt.deleteElementOrThrow(obj, mknum(float64(n-1))); e != nil {
			return mkundef(), e
		}
		if e := rt.setLengthOrThrow(obj, float64(n-1)); e != nil {
			return mkundef(), e
		}
		return first, nil
	})
	rt.defMethod(proto, "unshift", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		// 23.1.3.32: shift the tail up by argCount (holes Delete their target),
		// then prepend the new items.
		k := len(args)
		if k > 0 {
			if float64(n)+float64(k) > 9007199254740991 {
				return mkundef(), rt.typeError("Unshifting past the maximum array length")
			}
			if rt.arrayRejectsGrowth(obj) {
				return mkundef(), rt.typeError("Cannot add property " + numberToString(float64(n)) + ", object is not extensible")
			}
			for i := n; i > 0; i-- {
				from := i - 1
				to := i - 1 + k
				present, e := rt.hasElemE(obj, from)
				if e != nil {
					return mkundef(), e
				}
				if present {
					v, e := rt.getElement(obj, mknum(float64(from)))
					if e != nil {
						return mkundef(), e
					}
					if e := rt.setElementOrThrow(obj, mknum(float64(to)), v); e != nil {
						return mkundef(), e
					}
				} else {
					if e := rt.deleteElementOrThrow(obj, mknum(float64(to))); e != nil {
						return mkundef(), e
					}
				}
			}
			for i := 0; i < k; i++ {
				if e := rt.setElementOrThrow(obj, mknum(float64(i)), args[i]); e != nil {
					return mkundef(), e
				}
			}
		}
		if e := rt.setLengthOrThrow(obj, float64(n+k)); e != nil {
			return mkundef(), e
		}
		return mknum(float64(n + k)), nil
	})

	rt.defMethod(proto, "join", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// An array reachable from itself joins forever: each element's ToString
		// re-enters join. Every engine keeps a set of the arrays currently being
		// joined and renders a repeat as the empty string, so `a=[1]; a.push(a);
		// a.join()` is "1," rather than a stack overflow. The spec leaves this to
		// implementations, and agreeing with them is the whole point.
		if done, e := rt.enterJoin(this); done {
			return rt.newString(""), e
		}
		defer rt.exitJoin(this)

		// len is captured (step 2) BEFORE the separator's ToString (step 3): a
		// separator whose coercion resizes the array does not change the count.
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		sep := ","
		if len(args) > 0 && !args[0].IsUndefined() {
			s, e := rt.toStringValue(args[0])
			if e != nil {
				return mkundef(), e
			}
			sep = rt.strGo(s)
		}
		// Four bytes an element is a good guess and a bad promise: n is what the
		// array-like claims, so `Array.prototype.join.call({length: 2**53-1})`
		// asked make for a capacity Go rejects outright. See allocHint.
		out := make([]byte, 0, allocHint(n, 1<<18)*4)
		for i := 0; i < n; i++ {
			if i > 0 {
				out = append(out, sep...)
			}
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if el.IsNullish() {
				continue
			}
			s, e := rt.toStringValue(el)
			if e != nil {
				return mkundef(), e
			}
			out = append(out, rt.strBytes(s)...)
		}
		return rt.newStringBytes(out), nil
	})
	rt.defMethod(proto, "toString", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// array = ToObject(this); func = Get(array, "join"); if not callable, func is
		// %Object.prototype.toString%. So toString.call(true) → "[object Boolean]".
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		joinFn, e := rt.getField(obj, "join")
		if e != nil {
			return mkundef(), e
		}
		if rt.isCallable(joinFn) {
			return rt.callValue(joinFn, obj, nil)
		}
		tag, e := rt.objectToStringTag(obj)
		if e != nil {
			return mkundef(), e
		}
		return rt.internString(tag), nil
	})

	rt.defMethod(proto, "indexOf", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		target := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if n == 0 {
			return mknum(-1), nil
		}
		// fromIndex: relativeIndexE gives the spec's k (+Inf -> n so the loop
		// is skipped and we return -1; -Inf -> 0; negative counts from the end).
		k, e := rt.relativeIndexE(arg(args, 1), n)
		if e != nil {
			return mkundef(), e
		}
		for i := k; i < n; i++ {
			if !rt.hasElem(this, i) { // indexOf skips holes (HasProperty)
				continue
			}
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if rt.strictEquals(el, target) {
				return mknum(float64(i)), nil
			}
		}
		return mknum(-1), nil
	})
	rt.defMethod(proto, "includes", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		target := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if n == 0 {
			return mkfalse(), nil
		}
		start, e := rt.relativeIndexE(arg(args, 1), n)
		if e != nil {
			return mkundef(), e
		}
		for i := start; i < n; i++ {
			el, ee := rt.getElement(this, mknum(float64(i)))
			if ee != nil {
				return mkundef(), ee
			}
			if rt.sameValueZero(el, target) {
				return mktrue(), nil
			}
		}
		return mkfalse(), nil
	})
	rt.defMethod(proto, "at", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		d, e := rt.toNumber(arg(args, 0))
		if e != nil {
			return mkundef(), e
		}
		if math.IsNaN(d) {
			d = 0
		}
		k := int(math.Trunc(d))
		if k < 0 {
			k += n
		}
		if k < 0 || k >= n {
			return mkundef(), nil
		}
		return rt.getElement(this, mknum(float64(k)))
	})
	rt.defMethod(proto, "flatMap", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("flatMap mapper is not a function")
		}
		res, e := rt.arraySpeciesCreate(obj, 0)
		if e != nil {
			return mkundef(), e
		}
		// FlattenIntoArray with depth 1 and the mapper applied per source element.
		if _, e := rt.flattenIntoArray(res, obj, n, 0, 1, cb, arg(args, 1)); e != nil {
			return mkundef(), e
		}
		return res, nil
	})
	rt.defMethod(proto, "findLast", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		cb := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.findLast predicate is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := n - 1; i >= 0; i-- {
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), this))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(r) {
				return el, nil
			}
		}
		return mkundef(), nil
	})
	rt.defMethod(proto, "findLastIndex", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		cb := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.findLastIndex predicate is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := n - 1; i >= 0; i-- {
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), this))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(r) {
				return mknum(float64(i)), nil
			}
		}
		return mknum(-1), nil
	})
	rt.defMethod(proto, "copyWithin", 2, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		to, e := rt.relativeIndexE(arg(args, 0), n)
		if e != nil {
			return mkundef(), e
		}
		from, e := rt.relativeIndexE(arg(args, 1), n)
		if e != nil {
			return mkundef(), e
		}
		final := n
		if len(args) > 2 && !arg(args, 2).IsUndefined() {
			if final, e = rt.relativeIndexE(arg(args, 2), n); e != nil {
				return mkundef(), e
			}
		}
		count := final - from
		if count > n-to {
			count = n - to
		}
		// 23.1.3.4: copy in place with a direction chosen to avoid clobbering the
		// source when the ranges overlap; a hole in the source Deletes the target
		// (DeletePropertyOrThrow), and HasProperty/Get abrupts propagate.
		dir := 1
		if from < to && to < from+count {
			dir = -1
			from += count - 1
			to += count - 1
		}
		for ; count > 0; count-- {
			fromP := mknum(float64(from))
			toP := mknum(float64(to))
			present, e := rt.hasElemE(obj, from)
			if e != nil {
				return mkundef(), e
			}
			if present {
				v, e := rt.getElement(obj, fromP)
				if e != nil {
					return mkundef(), e
				}
				if e := rt.setElementOrThrow(obj, toP, v); e != nil {
					return mkundef(), e
				}
			} else {
				ok, e := rt.deleteElement(obj, toP)
				if e != nil {
					return mkundef(), e
				}
				if !ok {
					return mkundef(), rt.typeError("Cannot delete property '" + numberToString(float64(to)) + "'")
				}
			}
			from += dir
			to += dir
		}
		return obj, nil
	})
	// CreateArrayIterator is called on ? ToObject(this), so null/undefined (and a
	// throwing coercion) reject at call time rather than being swallowed later.
	rt.defMethod(proto, "entries", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		o, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		return rt.newIndexIterator(o, iterEntries), nil
	})
	rt.defMethod(proto, "keys", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		o, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		return rt.newIndexIterator(o, iterKeys), nil
	})
	valuesFn := rt.newNativeFunc("values", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		o, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		return rt.newIndexIterator(o, iterValues), nil
	})
	proto.defineOwn("values", valuesFn, attrWritable|attrConfigurable)
	if rt.symIterator != 0 {
		proto.defineOwnSymbol(rt.symIterator.handle(), valuesFn, attrWritable|attrConfigurable)
	}
	// ES2023 change-array-by-copy: non-mutating variants returning a new array.
	readAll := func(this Value) ([]Value, *ThrowError) {
		n, e := rt.lengthOf(this)
		if e != nil {
			return nil, e
		}
		// The by-copy methods ArrayCreate a result of this length: a length above
		// 2**32-1 is a RangeError, thrown before any element is read.
		if n > 0xFFFFFFFF {
			return nil, rt.rangeError("Invalid array length")
		}
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			if out[i], e = rt.getElement(this, mknum(float64(i))); e != nil {
				return nil, e
			}
		}
		return out, nil
	}
	fromSlice := func(vs []Value) Value {
		res := rt.newArray()
		ro := rt.objPtr(res)
		for i, v := range vs {
			rt.arraySet(ro, uint32(i), v)
		}
		return res
	}
	rt.defMethod(proto, "toReversed", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if n > 0xFFFFFFFF { // ArrayCreate: > 2**32-1
			return mkundef(), rt.rangeError("Invalid array length")
		}
		// A[i] = O[len-1-i]: the source is read from the end downward, using the
		// length captured once (a mid-iteration length change does not shift it).
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			if out[i], e = rt.getElement(this, mknum(float64(n-1-i))); e != nil {
				return mkundef(), e
			}
		}
		return fromSlice(out), nil
	})
	rt.defMethod(proto, "toSorted", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// A non-undefined, non-callable comparefn is a TypeError, checked before any
		// element is read.
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !rt.isCallable(cmp) {
			return mkundef(), rt.typeError("The comparison function must be either a function or undefined")
		}
		vs, e := readAll(this)
		if e != nil {
			return mkundef(), e
		}
		if e := rt.sortValues(vs, cmp); e != nil {
			return mkundef(), e
		}
		return fromSlice(vs), nil
	})
	rt.defMethod(proto, "with", 2, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// len, then ToIntegerOrInfinity(index) (a throwing coercion propagates) and
		// the bounds check, BEFORE reading any element.
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		ri, e := rt.toIntegerOrInfinity(arg(args, 0))
		if e != nil {
			return mkundef(), e
		}
		var idx int
		if ri >= 0 {
			if ri >= float64(n) { // includes +Infinity
				return mkundef(), rt.rangeError("Invalid index")
			}
			idx = int(ri)
		} else {
			if float64(n)+ri < 0 { // includes -Infinity
				return mkundef(), rt.rangeError("Invalid index")
			}
			idx = n + int(ri)
		}
		if n > 0xFFFFFFFF { // ArrayCreate: > 2**32-1
			return mkundef(), rt.rangeError("Invalid array length")
		}
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			if i == idx {
				out[i] = arg(args, 1)
			} else {
				out[i], _ = rt.getElement(this, mknum(float64(i)))
			}
		}
		return fromSlice(out), nil
	})
	rt.defMethod(proto, "toSpliced", 2, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// len, then coerce start/deleteCount, compute newLen and enforce the length
		// limits — all BEFORE reading any element (spec order; a throwing element
		// getter must not run when newLen overflows).
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		start := rt.relativeIndex(arg(args, 0), n)
		del := 0
		switch {
		case len(args) == 0:
			del = 0 // start absent: delete nothing
		case len(args) == 1:
			del = n - start // deleteCount absent: delete through the end
		default:
			del = int(argNum(rt, args, 1))
			if del < 0 {
				del = 0
			}
			if del > n-start {
				del = n - start
			}
		}
		var inserts []Value
		if len(args) > 2 {
			inserts = args[2:]
		}
		newLen := n - del + len(inserts)
		if float64(newLen) > 9007199254740991 { // 2**53-1
			return mkundef(), rt.typeError("Invalid array length")
		}
		if newLen > 0xFFFFFFFF { // ArrayCreate: > 2**32-1
			return mkundef(), rt.rangeError("Invalid array length")
		}
		out := make([]Value, 0, newLen)
		for i := 0; i < start; i++ {
			v, _ := rt.getElement(this, mknum(float64(i)))
			out = append(out, v)
		}
		out = append(out, inserts...)
		for i := start + del; i < n; i++ {
			v, _ := rt.getElement(this, mknum(float64(i)))
			out = append(out, v)
		}
		return fromSlice(out), nil
	})

	rt.defMethod(proto, "slice", 2, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		start, e := rt.relativeIndexE(arg(args, 0), n)
		if e != nil {
			return mkundef(), e
		}
		end := n
		if len(args) > 1 && !arg(args, 1).IsUndefined() {
			if end, e = rt.relativeIndexE(arg(args, 1), n); e != nil {
				return mkundef(), e
			}
		}
		count := end - start
		if count < 0 {
			count = 0
		}
		res, e := rt.arraySpeciesCreate(obj, count)
		if e != nil {
			return mkundef(), e
		}
		// Copy each present index (HasProperty walks the prototype) via
		// CreateDataPropertyOrThrow, then Set the result length.
		out := 0
		for k := start; k < end; k++ {
			present, e := rt.hasElemE(obj, k)
			if e != nil {
				return mkundef(), e
			}
			if present {
				el, e := rt.getElement(obj, mknum(float64(k)))
				if e != nil {
					return mkundef(), e
				}
				if e := rt.createDataProperty(res, mknum(float64(out)), el); e != nil {
					return mkundef(), e
				}
			}
			out++
		}
		if e := rt.setField(res, "length", mknum(float64(out))); e != nil {
			return mkundef(), e
		}
		return res, nil
	})
	rt.defMethod(proto, "concat", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		res, e := rt.arraySpeciesCreate(obj, 0)
		if e != nil {
			return mkundef(), e
		}
		idx := 0
		appendVal := func(v Value) *ThrowError {
			// IsConcatSpreadable: @@isConcatSpreadable (via [[Get]]) overrides the
			// default, which is IsArray(v).
			spread := rt.isArrayValue(v)
			if v.IsObjectLike() && rt.symIsConcatSpreadable != 0 { // IsObjectLike so a typed array's @@isConcatSpreadable is honored
				s, e := rt.getElement(v, rt.symIsConcatSpreadable)
				if e != nil {
					return e
				}
				if !s.IsUndefined() {
					spread = rt.toBoolean(s)
				}
			}
			if spread {
				vn, e := rt.lengthOf(v)
				if e != nil {
					return e
				}
				// The length check precedes the element loop: a spreadable whose
				// length would push the result past 2^53-1 is a TypeError up front,
				// not after 2^53 iterations.
				if float64(idx)+float64(vn) > float64(1<<53-1) {
					return rt.typeError("Array.prototype.concat result exceeds the maximum array length")
				}
				for i := 0; i < vn; i++ {
					if rt.hasElem(v, i) {
						el, e := rt.getElement(v, mknum(float64(i)))
						if e != nil {
							return e
						}
						if e := rt.createDataProperty(res, mknum(float64(idx)), el); e != nil {
							return e
						}
					}
					idx++
				}
			} else {
				if float64(idx) >= float64(1<<53-1) {
					return rt.typeError("Array.prototype.concat result exceeds the maximum array length")
				}
				if e := rt.createDataProperty(res, mknum(float64(idx)), v); e != nil {
					return e
				}
				idx++
			}
			return nil
		}
		if e := appendVal(obj); e != nil {
			return mkundef(), e
		}
		for _, a := range args {
			if e := appendVal(a); e != nil {
				return mkundef(), e
			}
		}
		rt.setField(res, "length", mknum(float64(idx)))
		return res, nil
	})
	rt.defMethod(proto, "reverse", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// Generic (23.1.3.26): honors holes via HasProperty so a hole reverses to
		// a hole (Delete), routing every step through Proxy traps.
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		for lower := 0; lower < n/2; lower++ {
			upper := n - 1 - lower
			lowerP := mknum(float64(lower))
			upperP := mknum(float64(upper))
			lowerExists, e := rt.hasElemE(obj, lower)
			if e != nil {
				return mkundef(), e
			}
			var lowerVal Value
			if lowerExists {
				if lowerVal, e = rt.getElement(obj, lowerP); e != nil {
					return mkundef(), e
				}
			}
			upperExists, e := rt.hasElemE(obj, upper)
			if e != nil {
				return mkundef(), e
			}
			var upperVal Value
			if upperExists {
				if upperVal, e = rt.getElement(obj, upperP); e != nil {
					return mkundef(), e
				}
			}
			switch {
			case lowerExists && upperExists:
				if e := rt.setElementOrThrow(obj, lowerP, upperVal); e != nil {
					return mkundef(), e
				}
				if e := rt.setElementOrThrow(obj, upperP, lowerVal); e != nil {
					return mkundef(), e
				}
			case upperExists:
				if e := rt.setElementOrThrow(obj, lowerP, upperVal); e != nil {
					return mkundef(), e
				}
				if e := rt.deleteElementOrThrow(obj, upperP); e != nil {
					return mkundef(), e
				}
			case lowerExists:
				if e := rt.deleteElementOrThrow(obj, lowerP); e != nil {
					return mkundef(), e
				}
				if e := rt.setElementOrThrow(obj, upperP, lowerVal); e != nil {
					return mkundef(), e
				}
			}
		}
		return obj, nil
	})

	// Iteration methods taking a callback(value, index, array).
	rt.defMethod(proto, "forEach", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.forEach callback is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // forEach skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if _, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), obj)); e != nil {
				return mkundef(), e
			}
		}
		return mkundef(), nil
	})
	rt.defMethod(proto, "map", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.map callback is not a function")
		}
		res, e := rt.arraySpeciesCreate(obj, n)
		if e != nil {
			return mkundef(), e
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // map skips holes (result keeps the hole)
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			mapped, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), obj))
			if e != nil {
				return mkundef(), e
			}
			if e := rt.createDataProperty(res, mknum(float64(i)), mapped); e != nil {
				return mkundef(), e
			}
		}
		return res, nil
	})
	rt.defMethod(proto, "filter", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.filter callback is not a function")
		}
		res, e := rt.arraySpeciesCreate(obj, 0)
		if e != nil {
			return mkundef(), e
		}
		outIdx := 0
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // filter skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			keep, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), obj))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(keep) {
				if e := rt.createDataProperty(res, mknum(float64(outIdx)), el); e != nil {
					return mkundef(), e
				}
				outIdx++
			}
		}
		return res, nil
	})
	rt.defMethod(proto, "reduce", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.reduce callback is not a function")
		}
		var acc Value
		i := 0
		if len(args) > 1 {
			acc = args[1]
		} else {
			// Seed the accumulator with the first present element (holes skipped).
			found := false
			for ; i < n; i++ {
				present, e := rt.hasElemE(obj, i)
				if e != nil {
					return mkundef(), e
				}
				if present {
					if acc, e = rt.getElement(obj, mknum(float64(i))); e != nil {
						return mkundef(), e
					}
					i++
					found = true
					break
				}
			}
			if !found {
				return mkundef(), rt.typeError("Reduce of empty array with no initial value")
			}
		}
		cbArgs := rt.newCallbackArgs(cb, 4)
		for ; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // reduce skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if acc, e = rt.callValue(cb, mkundef(), cbArgs.four(acc, el, mknum(float64(i)), obj)); e != nil {
				return mkundef(), e
			}
		}
		return acc, nil
	})

	rt.defMethod(proto, "splice", 2, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// ToObject(this value) first: splice writes `length` back, which a primitive
		// receiver would refuse.
		o, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		this = o
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		start, e := rt.relativeIndexE(arg(args, 0), n)
		if e != nil {
			return mkundef(), e
		}
		delCount := 0
		if len(args) == 1 {
			delCount = n - start
		} else if len(args) >= 2 {
			// actualDeleteCount = clamp(ToIntegerOrInfinity(deleteCount), 0, len-start).
			dcF, e := rt.toIntegerOrInfinity(arg(args, 1))
			if e != nil {
				return mkundef(), e
			}
			if dcF >= float64(n-start) {
				delCount = n - start
			} else if dcF > 0 {
				delCount = int(dcF)
			}
		}
		itemCount := 0
		if len(args) > 2 {
			itemCount = len(args) - 2
		}
		// The resulting length must not exceed 2^53-1 (integer-index limit).
		if float64(n)+float64(itemCount)-float64(delCount) > 9007199254740991 {
			return mkundef(), rt.typeError("Invalid array length")
		}
		// 23.1.3.28: collect removed elements (holes stay holes), shift the tail to
		// make room (Delete for holes), splice in the new items. HasProperty and
		// the Get/Set/Delete steps route through Proxy traps; the removed array is
		// built via ArraySpeciesCreate (reads constructor/@@species).
		removed, e := rt.arraySpeciesCreate(this, delCount)
		if e != nil {
			return mkundef(), e
		}
		for i := 0; i < delCount; i++ {
			if rt.hasElem(this, start+i) {
				el, e := rt.getElement(this, mknum(float64(start+i)))
				if e != nil {
					return mkundef(), e
				}
				if e := rt.createDataProperty(removed, mknum(float64(i)), el); e != nil {
					return mkundef(), e
				}
			}
		}
		rt.setField(removed, "length", mknum(float64(delCount)))
		var items []Value
		if len(args) > 2 {
			items = args[2:]
		}
		switch {
		case itemCount < delCount:
			for i := start; i < n-delCount; i++ {
				from := i + delCount
				to := i + itemCount
				if rt.hasElem(this, from) {
					v, _ := rt.getElement(this, mknum(float64(from)))
					if e := rt.setElementOrThrow(this, mknum(float64(to)), v); e != nil {
						return mkundef(), e
					}
				} else {
					if e := rt.deleteElementOrThrow(this, mknum(float64(to))); e != nil {
						return mkundef(), e
					}
				}
			}
			for i := n; i > n-delCount+itemCount; i-- {
				if e := rt.deleteElementOrThrow(this, mknum(float64(i-1))); e != nil {
					return mkundef(), e
				}
			}
		case itemCount > delCount:
			for i := n - delCount; i > start; i-- {
				from := i + delCount - 1
				to := i + itemCount - 1
				if rt.hasElem(this, from) {
					v, _ := rt.getElement(this, mknum(float64(from)))
					if e := rt.setElementOrThrow(this, mknum(float64(to)), v); e != nil {
						return mkundef(), e
					}
				} else {
					if e := rt.deleteElementOrThrow(this, mknum(float64(to))); e != nil {
						return mkundef(), e
					}
				}
			}
		}
		for i := 0; i < itemCount; i++ {
			rt.setElement(this, mknum(float64(start+i)), items[i])
		}
		if e := rt.setLengthOrThrow(this, float64(n-delCount+itemCount)); e != nil {
			return mkundef(), e
		}
		return removed, nil
	})
	rt.defMethod(proto, "toLocaleString", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		o, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		// Shares join's set: an element's toLocaleString can return an array that
		// contains the one being formatted, so the cycle crosses between the two
		// methods and one set has to cover both.
		if done, e := rt.enterJoin(o); done {
			return rt.newString(""), e
		}
		defer rt.exitJoin(o)
		n, e := rt.lengthOf(o)
		if e != nil {
			return mkundef(), e
		}
		var out []byte
		for i := 0; i < n; i++ {
			if i > 0 {
				out = append(out, ',')
			}
			el, e := rt.getElement(o, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if el.IsNullish() { // undefined/null contribute the empty string
				continue
			}
			// ToString(? Invoke(element, "toLocaleString")).
			tls, e := rt.getField(el, "toLocaleString")
			if e != nil {
				return mkundef(), e
			}
			if !rt.isCallable(tls) {
				return mkundef(), rt.typeError("element toLocaleString is not a function")
			}
			// The locales and options arguments are passed straight through:
			// ECMA-402 replaces the ECMA-262 definition of this method with
			// one that hands them to every element.
			r, e := rt.callValue(tls, el, []Value{arg(args, 0), arg(args, 1)})
			if e != nil {
				return mkundef(), e
			}
			s, e := rt.toStringValue(r)
			if e != nil {
				return mkundef(), e
			}
			out = append(out, rt.strBytes(s)...)
		}
		return rt.newStringBytes(out), nil
	})

	rt.defMethod(proto, "find", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		cb := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.find predicate is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		// find visits every index via Get (no hole skipping); a hole reads through
		// the prototype and the predicate still runs.
		for i := 0; i < n; i++ {
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), this))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(r) {
				return el, nil
			}
		}
		return mkundef(), nil
	})
	rt.defMethod(proto, "findIndex", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		cb := arg(args, 0)
		n, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.findIndex predicate is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			el, e := rt.getElement(this, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), this))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(r) {
				return mknum(float64(i)), nil
			}
		}
		return mknum(-1), nil
	})
	rt.defMethod(proto, "fill", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// Generic (23.1.3.6): ToObject, read length, then Set for each index in
		// range — works on array-likes and routes writes through Proxy traps. An
		// abrupt ToIntegerOrInfinity of start/end (Symbol, throwing valueOf) propagates.
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		val := arg(args, 0)
		start, e := rt.relativeIndexE(arg(args, 1), n)
		if e != nil {
			return mkundef(), e
		}
		end := n
		if len(args) > 2 && !arg(args, 2).IsUndefined() {
			if end, e = rt.relativeIndexE(arg(args, 2), n); e != nil {
				return mkundef(), e
			}
		}
		for i := start; i < end; i++ {
			if e := rt.setElementOrThrow(obj, mknum(float64(i)), val); e != nil {
				return mkundef(), e
			}
		}
		return obj, nil
	})
	rt.defMethod(proto, "flat", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		depth := 1
		if !arg(args, 0).IsUndefined() {
			d, e := rt.toIntegerOrInfinity(arg(args, 0))
			if e != nil {
				return mkundef(), e
			}
			switch {
			case d > 0x7FFFFFFF:
				depth = 0x7FFFFFFF
			case d < 0:
				depth = 0
			default:
				depth = int(d)
			}
		}
		res, e := rt.arraySpeciesCreate(obj, 0)
		if e != nil {
			return mkundef(), e
		}
		if _, e := rt.flattenIntoArray(res, obj, n, 0, depth, mkundef(), mkundef()); e != nil {
			return mkundef(), e
		}
		return res, nil
	})

	rt.defMethod(proto, "every", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.every callback is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // every skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), obj))
			if e != nil {
				return mkundef(), e
			}
			if !rt.toBoolean(r) {
				return mkfalse(), nil
			}
		}
		return mktrue(), nil
	})
	rt.defMethod(proto, "some", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.some callback is not a function")
		}
		cbArgs := rt.newCallbackArgs(cb, 3)
		for i := 0; i < n; i++ {
			present, e := rt.hasElemE(obj, i) // some skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			r, e := rt.callValue(cb, arg(args, 1), cbArgs.three(el, mknum(float64(i)), obj))
			if e != nil {
				return mkundef(), e
			}
			if rt.toBoolean(r) {
				return mktrue(), nil
			}
		}
		return mkfalse(), nil
	})
	rt.defMethod(proto, "lastIndexOf", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		target := arg(args, 0)
		length, e := rt.lengthOf(this)
		if e != nil {
			return mkundef(), e
		}
		if length == 0 {
			return mknum(-1), nil
		}
		// Default start is the last index; an explicit fromIndex (present, even if
		// undefined) is ToIntegerOrInfinity'd. -Inf (or a negative that lands before
		// index 0) yields -1; +Inf / a too-large start clamps to len-1.
		start := length - 1
		if len(args) > 1 {
			fromF, e := rt.toIntegerOrInfinity(args[1])
			if e != nil {
				return mkundef(), e
			}
			if math.IsInf(fromF, -1) {
				return mknum(-1), nil
			}
			if fromF >= 0 {
				if fromF < float64(length-1) {
					start = int(fromF)
				}
			} else {
				nf := float64(length) + fromF
				if nf < 0 {
					return mknum(-1), nil
				}
				start = int(nf)
			}
		}
		for i := start; i >= 0; i-- {
			if !rt.hasElem(this, i) { // lastIndexOf skips holes
				continue
			}
			el, ee := rt.getElement(this, mknum(float64(i)))
			if ee != nil {
				return mkundef(), ee
			}
			if rt.strictEquals(el, target) {
				return mknum(float64(i)), nil
			}
		}
		return mknum(-1), nil
	})
	rt.defMethod(proto, "reduceRight", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		cb := arg(args, 0)
		if !rt.isCallable(cb) {
			return mkundef(), rt.typeError("Array.prototype.reduceRight callback is not a function")
		}
		var acc Value
		i := n - 1
		if len(args) > 1 {
			acc = args[1]
		} else {
			found := false
			for ; i >= 0; i-- {
				present, e := rt.hasElemE(obj, i)
				if e != nil {
					return mkundef(), e
				}
				if present {
					if acc, e = rt.getElement(obj, mknum(float64(i))); e != nil {
						return mkundef(), e
					}
					i--
					found = true
					break
				}
			}
			if !found {
				return mkundef(), rt.typeError("Reduce of empty array with no initial value")
			}
		}
		cbArgsR := rt.newCallbackArgs(cb, 4)
		for ; i >= 0; i-- {
			present, e := rt.hasElemE(obj, i) // reduceRight skips holes
			if e != nil {
				return mkundef(), e
			}
			if !present {
				continue
			}
			el, e := rt.getElement(obj, mknum(float64(i)))
			if e != nil {
				return mkundef(), e
			}
			if acc, e = rt.callValue(cb, mkundef(), cbArgsR.four(acc, el, mknum(float64(i)), obj)); e != nil {
				return mkundef(), e
			}
		}
		return acc, nil
	})

	rt.defMethod(proto, "sort", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		cmp := arg(args, 0)
		if !cmp.IsUndefined() && !rt.isCallable(cmp) {
			return mkundef(), rt.typeError("The comparison function must be either a function or undefined")
		}
		obj, e := rt.toObjectValue(this)
		if e != nil {
			return mkundef(), e
		}
		n, e := rt.lengthOf(obj)
		if e != nil {
			return mkundef(), e
		}
		// SortIndexedProperties (skip-holes): collect the present elements via Get,
		// sort, write them back with Set, then Delete the trailing holes. This runs
		// entirely through the ordinary property protocol (getters/setters, the
		// prototype chain, Proxy traps) unlike an in-place dense sort.
		// Capacity for what is present, which is at most n and is nothing at all
		// for a `{length: 2**53-1}` that holds no elements. See allocHint.
		items := make([]Value, 0, allocHint(n, 1<<20))
		for k := 0; k < n; k++ {
			present, e := rt.hasElemE(obj, k)
			if e != nil {
				return mkundef(), e
			}
			if present {
				el, e := rt.getElement(obj, mknum(float64(k)))
				if e != nil {
					return mkundef(), e
				}
				items = append(items, el)
			}
		}
		itemCount := len(items)
		var sortErr *ThrowError
		sort.SliceStable(items, func(i, j int) bool {
			if sortErr != nil {
				return false
			}
			c, e := rt.sortCompare(items[i], items[j], cmp)
			if e != nil {
				sortErr = e
				return false
			}
			return c < 0
		})
		if sortErr != nil {
			return mkundef(), sortErr
		}
		for j := 0; j < itemCount; j++ {
			if e := rt.setElementOrThrow(obj, mknum(float64(j)), items[j]); e != nil {
				return mkundef(), e
			}
		}
		for j := itemCount; j < n; j++ {
			ok, e := rt.deleteElement(obj, mknum(float64(j)))
			if e != nil {
				return mkundef(), e
			}
			if !ok {
				return mkundef(), rt.typeError("Cannot delete array index during sort")
			}
		}
		return obj, nil
	})

	// Array constructor.
	ctor := rt.newNativeFunc("Array", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		res := rt.newArray()
		ro := rt.objPtr(res)
		ro.proto = rt.newTargetProto(rt.arrayProto) // honor new.target (subclassing)
		if len(args) == 1 && args[0].Type() == TNum {
			n := args[0].Number()
			if n < 0 || n != float64(uint32(n)) {
				return mkundef(), rt.rangeError("Invalid array length")
			}
			// The length is tracked without materializing holes, so `new
			// Array(4294967295)` costs nothing; elements appear when written.
			ro.arrLen = uint32(n)
			return res, nil
		}
		for _, a := range args {
			rt.arraySet(ro, ro.arrLen, a)
		}
		return res, nil
	})
	cobj := rt.objPtr(ctor)
	cobj.defineOwn("prototype", rt.arrayProto, 0)
	proto.defineOwn("constructor", ctor, attrWritable|attrConfigurable)
	rt.defMethod(cobj, "isArray", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		// IsArray unwraps a proxy chain, and a REVOKED proxy in it is a TypeError
		// rather than a plain false.
		ok, e := rt.isArrayE(arg(args, 0))
		return mkbool(ok), e
	})
	// Array.isTemplateObject: a template-strings object is a frozen array with a
	// frozen own `raw` array (as produced for a tagged template). A plain or
	// user-frozen array without such a `raw` is not one.
	rt.defMethod(cobj, "isTemplateObject", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		v := arg(args, 0)
		if v.Type() != TArr {
			return mkbool(false), nil
		}
		o := rt.objPtr(v)
		if o == nil || o.flags.extensible {
			return mkbool(false), nil
		}
		raw, ok := o.getOwn("raw")
		if !ok || raw.Type() != TArr {
			return mkbool(false), nil
		}
		ro := rt.objPtr(raw)
		return mkbool(ro != nil && !ro.flags.extensible), nil
	})
	rt.defMethod(cobj, "of", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		res, e := rt.arrayFromCtor(this, len(args))
		if e != nil {
			return mkundef(), e
		}
		for i, a := range args {
			if e := rt.createDataProperty(res, mknum(float64(i)), a); e != nil {
				return mkundef(), e
			}
		}
		if e := rt.setField(res, "length", mknum(float64(len(args)))); e != nil {
			return mkundef(), e
		}
		return res, nil
	})
	rt.defMethod(cobj, "from", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		src := arg(args, 0)
		mapFn := arg(args, 1)
		// A mapfn that is present but not callable (null, a Symbol, …) is a
		// TypeError up front, before any element is read.
		if !mapFn.IsUndefined() && !rt.isCallable(mapFn) {
			return mkundef(), rt.typeError("Array.from: mapfn is not a function")
		}
		mapEach := func(it Value, i int) (Value, *ThrowError) {
			if rt.isCallable(mapFn) {
				return rt.callValue(mapFn, arg(args, 2), []Value{it, mknum(float64(i))})
			}
			return it, nil
		}
		// usingIterator = GetMethod(items, @@iterator) — an observable [[Get]] that
		// precedes the array-like fallback (a Proxy's get trap sees @@iterator
		// first). When it is callable, the iterable path takes precedence and the
		// mapper runs per element so a throw closes the iterator.
		var usingIterator Value = mkundef()
		if !src.IsNullish() && rt.symIterator != 0 {
			m, e := rt.getMethodSym(src, rt.symIterator)
			if e != nil {
				return mkundef(), e
			}
			usingIterator = m
		}
		if rt.isCallable(usingIterator) {
			// Iterable path: A = IsConstructor(C) ? Construct(C) : ArrayCreate(0).
			// The constructor is called with NO arguments (the array-like path below
			// passes the length; this one does not).
			var res Value
			if rt.isConstructorValue(this) {
				v, ce := rt.construct(this, nil)
				if ce != nil {
					return mkundef(), ce
				}
				res = v
			} else {
				res = rt.newArray()
			}
			it, e := rt.callValue(usingIterator, src, nil)
			if e != nil {
				return mkundef(), e
			}
			if !it.IsObjectType() {
				return mkundef(), rt.typeError("[Symbol.iterator]() returned a non-object")
			}
			i := 0
			if e := rt.iterateIteratorWithClose(it, func(el Value) (bool, *ThrowError) {
				v, e := mapEach(el, i)
				if e != nil {
					return false, e
				}
				if e := rt.createDataProperty(res, mknum(float64(i)), v); e != nil {
					return false, e
				}
				i++
				return false, nil
			}); e != nil {
				return mkundef(), e
			}
			if e := rt.setLengthOrThrow(res, float64(i)); e != nil { // Set(A,"length",len,true)
				return mkundef(), e
			}
			return res, nil
		}
		if src.IsNullish() {
			return mkundef(), rt.typeError("Array.from requires an array-like or iterable object")
		}
		n, e := rt.lengthOf(src)
		if e != nil {
			return mkundef(), e
		}
		res, e := rt.arrayFromCtor(this, n)
		if e != nil {
			return mkundef(), e
		}
		for i := 0; i < n; i++ {
			el, _ := rt.getElement(src, mknum(float64(i)))
			v, e := mapEach(el, i)
			if e != nil {
				return mkundef(), e
			}
			if e := rt.createDataProperty(res, mknum(float64(i)), v); e != nil {
				return mkundef(), e
			}
		}
		if e := rt.setLengthOrThrow(res, float64(n)); e != nil { // Set(A,"length",len,true)
			return mkundef(), e
		}
		return res, nil
	})
	rt.defMethod(cobj, "fromAsync", 1, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		return rt.arrayFromAsync(this, arg(args, 0), arg(args, 1), arg(args, 2)), nil
	})
	// Array.prototype[Symbol.unscopables] (with-statement exclusion list).
	if rt.symUnscopables != 0 {
		unsc := rt.newObject(mknull())
		uo := rt.objPtr(unsc)
		for _, m := range []string{"at", "copyWithin", "entries", "fill", "find", "findIndex", "findLast", "findLastIndex", "flat", "flatMap", "includes", "keys", "toReversed", "toSorted", "toSpliced", "values"} {
			uo.defineOwn(m, mktrue(), attrDefault)
		}
		proto.defineOwnSymbol(rt.symUnscopables.handle(), unsc, attrConfigurable)
	}
	rt.defSpeciesGetter(ctor)
	rt.arrayCtor = ctor
	rt.defGlobal("Array", ctor)
}

// isArrayValue implements IsArray(v): true for an Array exotic object or a
// Proxy whose (transitive) target is one (23.1.2.2 / 7.2.2).
func (rt *Runtime) isArrayValue(v Value) bool {
	for i := 0; i < maxIsArrayUnwrap; i++ {
		if v.Type() == TArr {
			return true
		}
		o := rt.objPtr(v)
		if o == nil || o.proxy == nil {
			return false
		}
		v = o.proxy.target
	}
	return false
}

// maxIsArrayUnwrap bounds how deep IsArray will unwrap a chain of proxies.
//
// The spec recurses without a bound (7.2.2 step 3.c), so every engine stops
// where its stack does; V8 answers a 100k-deep chain and throws past 200k. The
// walk here is a loop and uses no Go stack at all, so the limit exists only to
// agree with that — and it must be far above maxProtoChainDepth, which was the
// old bound and made Array.isArray answer `false` for a 100k-deep chain that
// genuinely wrapped an array.
const maxIsArrayUnwrap = 128 * 1024

// isArrayE is IsArray(v) with abrupt completion: a revoked proxy in the unwrap
// chain throws a TypeError (7.2.2 step 3.a) rather than reporting false.
func (rt *Runtime) isArrayE(v Value) (bool, *ThrowError) {
	for i := 0; i < maxIsArrayUnwrap; i++ {
		if v.Type() == TArr {
			return true, nil
		}
		o := rt.objPtr(v)
		if o == nil || o.proxy == nil {
			return false, nil
		}
		if o.proxy.revoked {
			return false, rt.typeError("Cannot perform 'IsArray' on a proxy that has been revoked")
		}
		v = o.proxy.target
	}
	// The chain outran the budget. It cannot be cyclic — a Proxy's target is
	// fixed when it is built, so the target always predates it — which means the
	// only way here is a chain long enough that a recursive implementation would
	// have run out of stack. That is what V8 reports, and reporting it is much
	// better than the quiet `false` this used to return for a chain that really
	// did end at an array.
	return false, rt.rangeError("Maximum call stack size exceeded")
}

// flattenInto appends the elements of arr into dst, recursing into nested
// arrays up to depth levels (Array.prototype.flat).
// flattenIntoArray implements FlattenIntoArray(target, source, sourceLen, start,
// depth[, mapper, thisArg]) and returns the next target index. It is generic
// (HasProperty/Get on array-likes, CreateDataPropertyOrThrow into target) and a
// large depth (flat(Infinity)) is passed as a saturating int (real arrays can't
// nest 2^31 deep). depth <= 0 stops flattening.
func (rt *Runtime) flattenIntoArray(target, source Value, sourceLen, start, depth int, mapper, thisArg Value) (int, *ThrowError) {
	// An array reachable from itself makes the saturating depth pointless — every
	// level renews it — so the recursion is bounded on the Go stack instead.
	if e := rt.enterRecursion(); e != nil {
		return 0, e
	}
	defer rt.exitRecursion()
	targetIndex := start
	// Only flatMap passes a mapper; plain flat() has none and never calls out,
	// so the buffer is built only when there is something to call.
	var cbArgs callbackArgs
	if !mapper.IsUndefined() {
		cbArgs = rt.newCallbackArgs(mapper, 3)
	}
	for i := 0; i < sourceLen; i++ {
		present, e := rt.hasElemE(source, i)
		if e != nil {
			return 0, e
		}
		if !present {
			continue
		}
		el, e := rt.getElement(source, mknum(float64(i)))
		if e != nil {
			return 0, e
		}
		if !mapper.IsUndefined() {
			if el, e = rt.callValue(mapper, thisArg, cbArgs.three(el, mknum(float64(i)), source)); e != nil {
				return 0, e
			}
		}
		if depth > 0 && rt.isArrayValue(el) {
			elLen, e := rt.lengthOf(el)
			if e != nil {
				return 0, e
			}
			newDepth := depth - 1
			if depth >= 0x7FFFFFFF { // saturating +Infinity
				newDepth = depth
			}
			if targetIndex, e = rt.flattenIntoArray(target, el, elLen, targetIndex, newDepth, mkundef(), mkundef()); e != nil {
				return 0, e
			}
		} else {
			if float64(targetIndex) >= 9007199254740991 {
				return 0, rt.typeError("Array flatten result exceeds the maximum array length")
			}
			if e := rt.createDataProperty(target, mknum(float64(targetIndex)), el); e != nil {
				return 0, e
			}
			targetIndex++
		}
	}
	return targetIndex, nil
}

// relIndex resolves a slice/splice relative index (negative counts from end).
func relIndex(rt *Runtime, v Value, length, dflt int) int {
	if v.IsUndefined() {
		return dflt
	}
	n, _ := rt.toNumberPrimitive(v)
	i := int(n)
	if i < 0 {
		i += length
		if i < 0 {
			i = 0
		}
	}
	if i > length {
		i = length
	}
	return i
}

// enterJoin marks an array as being joined and reports whether it already was.
// A repeat renders as the empty string, which is how every engine terminates a
// cyclic Array.prototype.join / toLocaleString instead of recursing forever.
//
// The set is keyed by object identity and entries are removed on the way out, so
// it holds only arrays with a live join on the Go stack — each of which is
// reachable from that frame anyway, and so is not something the collector could
// have freed.
func (rt *Runtime) enterJoin(v Value) (bool, *ThrowError) {
	o := rt.objPtr(v)
	if o == nil {
		return false, nil
	}
	if rt.joining[o] {
		return true, nil
	}
	if rt.joining == nil {
		rt.joining = map[*object]bool{}
	}
	rt.joining[o] = true
	return false, nil
}

func (rt *Runtime) exitJoin(v Value) {
	if o := rt.objPtr(v); o != nil {
		delete(rt.joining, o)
	}
}
