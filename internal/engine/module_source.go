package engine

// The source phase: `import source x from "m"` and `import.source("m")` ask for
// what a module was compiled from, as an object, rather than for its namespace.
//
// JavaScript modules have no such object — GetModuleSource of a source text
// module throws a SyntaxError — so what there is to import is up to the host:
// WebAssembly is the reason the phase exists. An embedder says which specifiers
// name a module with a source; every other one fails the way the spec has
// JavaScript fail.

// ProvideModuleSource makes specifier name a host module that exports nothing
// and has a source, an instance of a class called className. The class is an
// ordinary one of the host's as far as a script can see: its prototype inherits
// from %AbstractModuleSource%.prototype, and @@toStringTag answers className.
func (rt *Runtime) ProvideModuleSource(specifier, className string) {
	if rt.hostSources == nil {
		rt.hostSources = map[string]string{}
	}
	rt.hostSources[specifier] = className
}

// hostSourceModule builds the record of a module ProvideModuleSource named.
func (rt *Runtime) hostSourceModule(key, className string) *moduleRecord {
	base, _ := rt.getField(rt.abstractModuleSource(), "prototype")
	class := rt.newObject(base) // the host class's prototype
	src := rt.newObject(class)
	rt.objPtr(src).setSlot(slotModuleSourceClass, rt.newString(className))
	return &moduleRecord{path: key, status: modEvaluated, source: src}
}

// abstractModuleSource returns %AbstractModuleSource%, which no property of the
// global object leads to.
func (rt *Runtime) abstractModuleSource() Value {
	if rt.abstractModuleSourceCtor != 0 {
		return rt.abstractModuleSourceCtor
	}
	ctor := rt.newNativeFunc("AbstractModuleSource", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
		return mkundef(), rt.typeError("Abstract class AbstractModuleSource not directly constructable")
	})
	rt.abstractModuleSourceCtor = ctor
	co := rt.objPtr(ctor)
	co.flags.isConstructor = true
	proto := rt.newObject(rt.objectProto)
	co.defineOwn("prototype", proto, 0)
	po := rt.objPtr(proto)
	po.defineOwn("constructor", ctor, attrWritable|attrConfigurable)
	if rt.symToStringTag != 0 {
		get := rt.newNativeFunc("get [Symbol.toStringTag]", 0, func(rt *Runtime, this Value, args []Value) (Value, *ThrowError) {
			if o := rt.objPtr(this); o != nil {
				if name := o.getSlot(slotModuleSourceClass); name.IsString() {
					return name, nil
				}
			}
			return mkundef(), nil
		})
		po.defineAccessorSymbol(rt.symToStringTag.handle(), get, mkundef(), true, false, attrConfigurable)
	}
	return ctor
}

// moduleSourceOf is the module's [[ModuleSource]]; ok is false for one without.
func (m *moduleRecord) moduleSourceOf() (Value, bool) { return m.source, m.source != 0 }

// importModuleSource is the runtime half of `import source x from "m"`. Linking
// has already established that m has a source.
func (rt *Runtime) importModuleSource(spec, referrer string) (Value, *ThrowError) {
	if m, ok := rt.modules[rt.resolveSpecifier(spec, referrer)]; ok {
		if src, ok := m.moduleSourceOf(); ok {
			return src, nil
		}
	}
	return mkundef(), rt.noModuleSource(spec)
}

func (rt *Runtime) noModuleSource(spec string) *ThrowError {
	return rt.syntaxError(noModuleSourceMsg(spec))
}

func noModuleSourceMsg(spec string) string {
	bare, _ := splitModuleKey(spec)
	return "module '" + bare + "' has no source phase"
}

// importModuleSourceDynamic is import.source(): the promise settles with the
// module's source once the module is loaded, and nothing is linked or evaluated.
func (rt *Runtime) importModuleSourceDynamic(spec, referrer string) Value {
	promise, cap := rt.makePromise()
	rt.enqueueMicrotask(func() {
		m, se, e := rt.instantiateModule(spec, referrer)
		if e == nil && se != nil {
			e = rt.syntaxError(se.Msg)
		}
		if e != nil {
			rt.rejectPromise(cap, e.Value)
			return
		}
		if src, ok := m.moduleSourceOf(); ok {
			rt.resolvePromise(promise, cap, src)
			return
		}
		rt.rejectPromise(cap, rt.noModuleSource(spec).Value)
	}, promise)
	return promise
}
