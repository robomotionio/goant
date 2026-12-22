package engine

import (
	"strings"
	"testing"
)

// decoratorLog runs src, which records what happens with log(…), and returns the
// record.
func decoratorLog(t *testing.T, src string) string {
	t.Helper()
	rt := New()
	v, e := rt.evalInGlobalScope("var out = []; function log(...a) { out.push(a.join(' ')) }\n"+src+"\nout.join('|')", false)
	if e != nil {
		t.Fatalf("uncaught %s", rt.strGo(mustString(rt, e.Value)))
	}
	return rt.strGo(v)
}

func mustString(rt *Runtime, v Value) Value {
	s, e := rt.toStringValue(v)
	if e != nil {
		return rt.newString("?")
	}
	return s
}

func TestDecorators(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"evaluation then application", `
			const d = n => (log('eval', n), (v, c) => log('apply', n, c.kind, String(c.name)));
			const k = n => (log('key', n), n);
			@d('cls') class C {
				@d('f') [k('f')] = 1;
				@d('m1') @d('m2') [k('m')]() {}
				@d('sf') static [k('sf')] = 1;
				@d('sm') static [k('sm')]() {}
			}`,
			"eval cls|eval f|key f|eval m1|eval m2|key m|eval sf|key sf|eval sm|key sm|" +
				"apply sm method sm|apply m2 method m|apply m1 method m|apply sf field sf|apply f field f|apply cls class C"},
		{"method replaced", `
			const twice = (f, c) => function (...a) { return f.apply(this, a) * 2 };
			class C { x = 5; @twice m(n) { return this.x + n } @twice static s() { return 4 } @twice get g() { return 3 } }
			log(new C().m(1), C.s(), new C().g, Object.keys(C.prototype).length)`,
			"12 8 6 0"},
		{"private method and access", `
			let acc;
			const wrap = (f, c) => { acc = c.access; log(c.name, c.private, c.static); return function () { return 'w' + f.call(this) } };
			class C { @wrap #m() { return 1 } call() { return this.#m() } @wrap static #s() { return 2 } static t() { return C.#s() } }
			const c = new C(); log(c.call(), C.t(), acc.has(c), acc.has({}), acc.get(c).call(c))`,
			"#s true true|#m true false|w1 w2 true false w1"},
		{"field initializers run outermost first", `
			const add = n => (_, c) => v => (log('init', n, v), v + n);
			class C { @add('a') @add('b') x = 'x'; @add('s') static y = 'y'; @add('p') #z = 'z'; z() { return this.#z } }
			const c = new C(); log(c.x, C.y, c.z())`,
			"init s y|init a x|init b xa|init p z|xab ys zp"},
		{"accessor", `
			const dbl = ({ get, set }, c) => (log(c.kind), {
				get() { return get.call(this) * 2 }, set(v) { set.call(this, v + 1) }, init(v) { return v * 10 } });
			class C { @dbl accessor x = 1; @dbl static accessor y = 2; accessor z = 3; @dbl accessor #p = 4; p() { return this.#p } }
			const c = new C(); log(c.x, C.y, c.z, c.p()); c.x = 1; log(c.x);
			log(Object.keys(c).length, typeof Object.getOwnPropertyDescriptor(C.prototype, 'x').set)`,
			"accessor|accessor|accessor|20 40 3 80|4|0 function"},
		{"class replaced", `
			const sub = (C, c) => class extends C { extra() { return c.name } };
			@sub class C { static self = C; static make() { return new C() } }
			log(C.self === C, C.make().extra(), new C() instanceof C)`,
			"true C true"},
		{"addInitializer", `
			let late;
			const reg = n => (_, c) => { late = c.addInitializer; c.addInitializer(function () { log('run', n, typeof this) }) };
			@reg('cls') class C { @reg('m') m() {} @reg('f') f = log('init f'); @reg('s') static s() {} @reg('sf') static sf = log('init sf') }
			log('made'); new C();
			try { late(() => {}) } catch (e) { log(e.name) }`,
			"run s function|init sf|run sf function|run cls function|made|run m object|init f|run f object|TypeError"},
		{"receiver", `
			const o = { n: 7, d(v, c) { log(this.n) }, make() { return function () { log(this === undefined) } } };
			(function () { 'use strict'; class C { @o.d a() {} @(o.d.bind({ n: 8 })) b() {} } }()); 
			o.make = function () { 'use strict'; return function () { log(this === undefined) } }; class D { @o.make() a() {} }`,
			"7|8|true"},
		{"bad results throw", `
			for (const src of ['class C { @(() => 1) m() {} }', 'class C { @(() => 1) f }', 'class C { @(() => 1) accessor a }', '@(() => 1) class C {}', 'class C { @(1) m() {} }'])
				try { eval(src); log('no') } catch (e) { log(e.name) }`,
			"TypeError|TypeError|TypeError|TypeError|TypeError"},
		{"syntax", `
			for (const src of ['@d function f() {}', 'class C { @d constructor() {} }', 'class C { @d static {} }', '@d[0] class C {}', '@d', 'if (1) @d class C {}', 'class C { accessor x() {} }', 'class C { accessor constructor }'])
				try { new Function(src); log('no', src) } catch (e) { log(e.name) }
			class C { accessor = 1; static accessor() { return 2 } } log(new C().accessor, C.accessor());
			class D { accessor
				x = 1 } log(Object.keys(new D()))`,
			strings.Repeat("SyntaxError|", 8) + "1 2|accessor,x"},
		{"computed accessor", `
			let n = 0; class C { accessor [(n++, 'k')] = () => 1; static accessor [(n++, 's')] = () => 2 }
			const c = new C(); new C(); log(n, c.k.name, C.s.name, c.k(), C.s())`,
			"2 k s 1 2"},
		{"nested in a key", `
			const d = n => (_, c) => c.addInitializer(() => log(n));
			class A { @d('outer') m() {} [(class { @d('inner') m() {} }, 'k')]() {} } new A()`,
			"outer"},
		{"fresh per evaluation", `
			const made = [1, 2].map(i => class { @((_, c) => v => v + i) x = 10; accessor y = i });
			log(new made[0]().x, new made[1]().x, new made[0]().y);
			const cs = []; for (const i of [1, 2]) cs.push(class { @((_, c) => v => v + i) x = 10 }); log(new cs[0]().x, new cs[1]().x)`,
			"11 12 1|11 12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decoratorLog(t, tc.src); got != tc.want {
				t.Errorf("\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}
