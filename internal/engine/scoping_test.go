package engine

import "testing"

// Scoping and completion rules that test262 does not reach, or reaches only by
// way of something else. Each of these gave a wrong answer once.
func TestScopingAndCompletions(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"a field initializer does not see the constructor's scope", `
			var y = 'outer';
			class A { f = () => y; g = y; constructor(y) { var z; this.h = y } }
			const a = new A('p'); log(a.f(), a.g, a.h);
			class B extends A { k = y; constructor(y) { (() => super(y))() } } log(new B('q').k)`,
			"outer outer p|outer"},
		{"fields are initialized wherever super() is called", `
			class A {}
			const show = C => { const c = new C(); log(c.k, c.p()) };
			show(class extends A { k = 1; #p = 2; p() { return this.#p } constructor() { (() => super())() } });
			show(class extends A { k = 1; #p = 2; p() { return this.#p } constructor() { eval('super()') } });
			show(class extends A { k = 1; #p = 2; p() { return this.#p } constructor() { eval('(() => super())()') } });
			show(class extends A { k = 1; #p = 2; p() { return this.#p } constructor(a) { if (a) (() => super())(); else super() } });
			class O extends A { k = 3; constructor() { super(); class I extends A { constructor() { (() => super())() } } this.i = Object.keys(new I()).length } }
			log(new O().i)`,
			"1 2|1 2|1 2|1 2|0"},
		{"a binding inside with is nearer than the object", `
			with ({ a: 1, b: 2 }) { let a = 3; log(a, b); (() => log(a, b))() }
			with ({ v: 1 }) (function () { var v = 2; (() => log(v))() })()`,
			"3 2|3 2|2"},
		{"global eval inside with", `
			with ({ x: 1 }) { log(eval('x')); eval('var x = 5'); log(x) } log(typeof x)`,
			"1|5|undefined"},
		{"nested eval declares in the function", `
			(function () { eval("eval('var q = 2')"); log(q) })();
			(function (z) { eval("eval('var z = 2')"); log(z) })(1)`,
			"2|2"},
		{"parameters and body have an environment each", `
			function f(a, b = () => a) { var a = 1; return b() } log(f(5));
			function g(a, b = () => a) { var a; a = 3; return b() + a } log(g(5));
			function h(a, b = () => a) { a = 1; return b() } log(h(5))`,
			"5|8|1"},
		{"completions of nested finally blocks", `
			function f() { try { return 'r' } finally { for (;;) { try { break } finally { } } } } log(f());
			function g() { try { throw 't' } finally { try { throw 'u' } catch { } } }
			try { g() } catch (e) { log(e) }
			function h() { for (;;) { try { return 1 } finally { break } } return 'b' } log(h())`,
			"r|t|b"},
		{"block functions are copied out when evaluated", `
			(function () { log(typeof f); { log(typeof f); f = 1; function f() {} log(typeof f) } log(typeof f) })();
			(function () { switch (1) { case 0: function g() {} } log(typeof g) })()`,
			"undefined|function|number|number|undefined"},
		{"strictness of a class in sloppy code ends with it", `
			const o = Object.freeze({ x: 1 });
			(function () {
				try { class A extends (o.x = 2, Object) {} } catch (e) { log(e.name) }
				o.x = 3; log('quiet');
				class B { [(() => 'k')()]() {} } o.x = 4; log('quiet');
			})()`,
			"TypeError|quiet|quiet"},
		{"classes in a loop are separate", `
			const cs = []; for (const n of ['a', 'b']) cs.push(class { static #p = n; static p() { return this.#p } ['m' + n]() { return n } });
			log(cs[0].p(), cs[1].p(), new cs[0]().ma(), new cs[1]().mb())`,
			"a b a b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scriptLog(t, tc.src); got != tc.want {
				t.Errorf("\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}
