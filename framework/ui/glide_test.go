package ui

import (
	"strings"
	"testing"

	"github.com/dop251/goja"
)

func TestGlide_SEC40_NoNewFunctionOrWith(t *testing.T) {
	// 1. Shipped GlideJS must have ZERO occurrences of new Function and with(
	if strings.Contains(GlideJS, "new Function") {
		t.Errorf("Security violation: GlideJS contains 'new Function'!")
	}
	if strings.Contains(GlideJS, "with(scope)") || strings.Contains(GlideJS, "with (scope)") {
		t.Errorf("Security violation: GlideJS contains 'with(scope)'!")
	}

	// 2. FORBIDDEN_IDENTIFIERS must block global scope access
	forbidden := []string{"'window'", "'document'", "'cookie'", "'global'", "'eval'", "'Function'"}
	for _, id := range forbidden {
		if !strings.Contains(GlideJS, id) {
			t.Errorf("Expected FORBIDDEN_IDENTIFIERS to contain %s", id)
		}
	}
}

func TestGlide_SEC41_SinkGuards(t *testing.T) {
	// 1. Attribute safety check must block on* event handlers and javascript: URLs
	if !strings.Contains(GlideJS, "isSafeAttribute") {
		t.Fatal("Expected GlideJS to contain isSafeAttribute helper")
	}
	if !strings.Contains(GlideJS, "javascript:") {
		t.Errorf("Expected isSafeAttribute to check for 'javascript:' pseudo-protocol")
	}
	if !strings.Contains(GlideJS, "startsWith('on')") {
		t.Errorf("Expected isSafeAttribute to block inline on* event handler attributes")
	}

	// 2. gs-raw must be supported and gs-html must produce a console warning
	if !strings.Contains(GlideJS, "gs-raw") {
		t.Errorf("Expected GlideJS to support gs-raw explicit safe sink")
	}
	if !strings.Contains(GlideJS, `console.warn('[Glide Security] "gs-html" writes raw unescaped HTML`) {
		t.Errorf("Expected GlideJS to issue a security warning on gs-html")
	}
}

func TestGlide_SEC42_PersistOptIn(t *testing.T) {
	// 1. LocalStorage must only be populated when opt-in gs-persist attribute is present
	if !strings.Contains(GlideJS, "canPersist") || !strings.Contains(GlideJS, "gs-persist") {
		t.Errorf("Expected GlideJS to check for gs-persist opt-in attribute")
	}

	// 2. State keys must be namespaced with gs_persist_
	if !strings.Contains(GlideJS, "gs_persist_") {
		t.Errorf("Expected GlideJS to namespace persisted keys with gs_persist_")
	}

	// 3. Glide must expose clearPersistedState for session logout clearing
	if !strings.Contains(GlideJS, "clearPersistedState") {
		t.Errorf("Expected Glide to export clearPersistedState method")
	}
}

func TestGlide_SEC43_RouterOKAndOriginGuard(t *testing.T) {
	// 1. Same-origin URL validation before fetching
	if !strings.Contains(GlideJS, "targetUrl.origin !== window.location.origin") {
		t.Errorf("Expected Glide router navigate() to verify same-origin")
	}

	// 2. Check res.ok before morphing
	if !strings.Contains(GlideJS, "!res.ok") {
		t.Errorf("Expected Glide router navigate() to check res.ok")
	}

	// 3. Handle 404 explicitly and shield 500 from morphing
	if !strings.Contains(GlideJS, "status === 404") {
		t.Errorf("Expected Glide router navigate() to handle 404 status")
	}
	if !strings.Contains(GlideJS, "Navigation failed with HTTP") {
		t.Errorf("Expected Glide router navigate() to log HTTP failure on non-OK")
	}
}

func TestGlide_EnhanceDirective(t *testing.T) {
	// 1. Verify gs-enhance directive is recognized
	if !strings.Contains(GlideJS, "form[gs-enhance]") {
		t.Errorf("Expected GlideJS to query for form[gs-enhance]")
	}

	// 2. Verify AJAX submission and event dispatching
	if !strings.Contains(GlideJS, "glide:enhance-submit") {
		t.Errorf("Expected GlideJS to dispatch glide:enhance-submit event")
	}
	if !strings.Contains(GlideJS, "glide:enhance-success") {
		t.Errorf("Expected GlideJS to dispatch glide:enhance-success event")
	}
	if !strings.Contains(GlideJS, "glide:enhance-error") {
		t.Errorf("Expected GlideJS to dispatch glide:enhance-error event")
	}

	// 3. Verify loading class
	if !strings.Contains(GlideJS, "gs-submitting") {
		t.Errorf("Expected GlideJS to toggle gs-submitting class")
	}
}

func TestGlide_RouterUpgrades(t *testing.T) {
	requiredTokens := []string{
		"window.location.pathname + window.location.search + window.location.hash",
		"aria-busy",
		"AbortController",
		"glide:navigate-start",
		"glide:navigate-end",
		"glide:navigate-error",
		"gs-key",
		"gs-ignore",
		"[gs-route-target=\"",
		"saveData",
		"no-store",
		"text/html",
		"parsed.protocol === 'http:' || parsed.protocol === 'https:'",
		"getAttribute('gs-route') === 'off'",
		"timedOut = true",
		"unsubscribe",
		"targetName",
		"inFlightPrefetches",
		"invalidateCache",
		"gs-route-error-banner",
		"origFetch",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(GlideJS, tok) {
			t.Errorf("expected GlideJS to contain %q", tok)
		}
	}
}

func TestGlide_RouterBehaviorExecution(t *testing.T) {
	vm := goja.New()
	if err := vm.Set("global", vm.GlobalObject()); err != nil {
		t.Fatalf("set global: %v", err)
	}

	harness := `
var window = global;
var globalThis = global;
var console = { log: function(){}, warn: function(){}, error: function(){} };
var nextTimerId = 1;
function setTimeout(fn, ms) { return nextTimerId++; }
function clearTimeout(id) {}
function AbortController() {
  this.signal = { aborted: false };
  this.abort = function() { this.signal.aborted = true; };
}
function URL(u, base) {
  var s = String(u || '');
  if (s.indexOf('http://') === 0 || s.indexOf('https://') === 0) {
    var rest = s.replace(/^https?:\/\/[^/]+/, '');
    var qIdx = rest.indexOf('?');
    var hIdx = rest.indexOf('#');
    this.protocol = s.indexOf('https://') === 0 ? 'https:' : 'http:';
    this.origin = 'http://localhost';
    this.pathname = qIdx >= 0 ? rest.slice(0, qIdx) : (hIdx >= 0 ? rest.slice(0, hIdx) : (rest || '/'));
    this.search = qIdx >= 0 ? (hIdx >= 0 ? rest.slice(qIdx, hIdx) : rest.slice(qIdx)) : '';
    this.hash = hIdx >= 0 ? rest.slice(hIdx) : '';
    this.href = s;
  } else {
    this.protocol = 'http:';
    this.origin = 'http://localhost';
    var q = s.indexOf('?');
    this.pathname = q >= 0 ? s.slice(0, q) : (s || '/');
    this.search = q >= 0 ? s.slice(q) : '';
    this.hash = '';
    this.href = 'http://localhost' + (s.charAt(0) === '/' ? s : '/' + s);
  }
}
var listeners = {};
var dispatchedEvents = [];
function addEventListener(t, fn) { (listeners[t] = listeners[t] || []).push(fn); }
function dispatchEvent(ev) { dispatchedEvents.push(ev); }
var bodyEl = {
  id: 'app-body',
  innerHTML: '<div id="c">Initial</div>',
  attributes: {},
  children: [],
  childNodes: [],
  nodeType: 1,
  nodeName: 'BODY',
  style: {},
  getAttribute: function(k) { return this.attributes[k] || null; },
  setAttribute: function(k, v) { this.attributes[k] = String(v); },
  hasAttribute: function(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k); },
  removeAttribute: function(k) { delete this.attributes[k]; },
  appendChild: function(el) { this.children.push(el); this.childNodes.push(el); return el; },
  removeChild: function(el) {
    this.children = this.children.filter(function(c) { return c !== el; });
    this.childNodes = this.children;
  },
  querySelector: function() { return null; },
  querySelectorAll: function() { return []; },
  contains: function() { return false; },
};
var fetchCalls = [];
var mockResponses = {
  '/inbox': { ok: true, status: 200, redirected: false, url: 'http://localhost/inbox', ct: 'text/html', cc: '', text: '<body><div id="c">InboxV1</div></body>' },
  '/missing': { ok: false, status: 404, redirected: false, url: 'http://localhost/missing', ct: 'text/plain', cc: '', text: '404 Not Found' },
  '/boom': { ok: false, status: 500, redirected: false, url: 'http://localhost/boom', ct: 'text/html', cc: '', text: '<body><h1>500 Secret Stack Trace</h1></body>' },
  '/move': { ok: true, status: 200, redirected: false, url: 'http://localhost/move', ct: 'application/json', cc: '', text: '{}' },
};
var location = { href: 'http://localhost/', origin: 'http://localhost', pathname: '/', search: '', hash: '' };
var history = {
  state: null,
  pushState: function(s, _, u) { this.state = s; location.pathname = u; location.href = 'http://localhost' + u; },
  replaceState: function(s, _, u) { this.state = s; location.pathname = u; location.href = 'http://localhost' + u; },
};
function scrollTo() {}
function CustomEvent(n, o) { this.type = n; this.detail = o && o.detail; }
function DOMParser() {
  this.parseFromString = function(html) {
    return {
      title: '',
      body: { innerHTML: html, children: [], childNodes: [], attributes: {}, getAttribute: function(){ return null; }, querySelector: function(){ return null; }, querySelectorAll: function(){ return []; } },
      querySelector: function() { return null; },
    };
  };
}
var document = {
  readyState: 'complete',
  body: bodyEl,
  head: bodyEl,
  documentElement: bodyEl,
  activeElement: null,
  addEventListener: function(t, fn) { (listeners[t] = listeners[t] || []).push(fn); },
  dispatchEvent: function(ev) { dispatchedEvents.push(ev); },
  querySelector: function() { return null; },
  querySelectorAll: function() { return []; },
  getElementById: function(id) {
    for (var i = 0; i < bodyEl.children.length; i++) {
      if (bodyEl.children[i].id === id) return bodyEl.children[i];
    }
    return null;
  },
  createElement: function(tag) {
    return {
      tagName: tag.toUpperCase(),
      attributes: {},
      style: {},
      children: [],
      childNodes: [],
      setAttribute: function(k, v) { this.attributes[k] = String(v); },
      getAttribute: function(k) { return this.attributes[k] || null; },
      removeAttribute: function(k) { delete this.attributes[k]; },
      addEventListener: function() {},
      appendChild: function(c) { this.children.push(c); return c; },
      parentNode: bodyEl,
    };
  },
};
var navigator = {};
function fetch(url, init) {
  var m = ((init && init.method) || 'GET').toUpperCase();
  fetchCalls.push({ url: String(url), method: m });
  var r = mockResponses[url];
  if (!r) {
    return Promise.reject(new Error('unknown url: ' + url));
  }
  return Promise.resolve({
    ok: r.ok,
    status: r.status,
    redirected: r.redirected,
    url: r.url,
    headers: {
      get: function(n) {
        n = String(n).toLowerCase();
        return n === 'content-type' ? r.ct : (n === 'cache-control' ? r.cc : '');
      },
    },
    text: function() { return Promise.resolve(r.text); },
  });
}
` + GlideJS + `
var __testResult = { done: false, err: null };
(function() {
  if (typeof global.Glide !== 'object' || typeof global.Glide.invalidateCache !== 'function') {
    __testResult = { done: true, err: 'Glide.invalidateCache missing' };
    return;
  }
  if (!listeners['click'] || listeners['click'].length === 0) {
    __testResult = { done: true, err: 'Glide did not register document click listener' };
    return;
  }
  var makeLink = function(href) {
    var link = {
      tagName: 'A',
      href: 'http://localhost' + href,
      attributes: { href: href },
      getAttribute: function(k) { return this.attributes[k] || null; },
      hasAttribute: function(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k); },
      closest: function(sel) { return sel === 'a' ? link : null; },
    };
    return link;
  };
  var clickLink = function(href) {
    var link = makeLink(href);
    var ev = {
      button: 0,
      metaKey: false,
      ctrlKey: false,
      shiftKey: false,
      altKey: false,
      defaultPrevented: false,
      preventDefault: function() { this.defaultPrevented = true; },
      target: link,
    };
    listeners['click'].forEach(function(fn) { fn(ev); });
    return ev;
  };

  // 1. Click /boom (500 text/html) -> SEC-43 guard must NOT overwrite bodyEl.innerHTML
  var beforeHTML = bodyEl.innerHTML;
  var evBoom = clickLink('/boom');
  if (!evBoom.defaultPrevented) {
    __testResult = { done: true, err: 'expected Glide click handler to intercept internal link /boom' };
    return;
  }
  Promise.resolve().then(function() { return Promise.resolve(); }).then(function() {
    if (bodyEl.innerHTML.indexOf('Secret Stack Trace') !== -1) {
      __testResult = { done: true, err: 'SEC-43 violation: 500 HTML body replaced live DOM' };
      return;
    }
    if (bodyEl.innerHTML !== beforeHTML) {
      __testResult = { done: true, err: 'expected live DOM to remain unchanged on 500 error' };
      return;
    }
    var hasNavErr = dispatchedEvents.some(function(e) { return e && e.type === 'glide:navigate-error'; });
    if (!hasNavErr) {
      __testResult = { done: true, err: 'expected glide:navigate-error event on 500 response' };
      return;
    }
    // 2. Non-GET fetch invalidates cache
    return global.fetch('/move', { method: 'POST' });
  }).then(function() {
    if (fetchCalls.length !== 2) {
      __testResult = { done: true, err: 'expected 2 fetch calls (/boom + /move), got ' + fetchCalls.length };
      return;
    }
    __testResult = { done: true, err: null };
  }).catch(function(e) {
    __testResult = { done: true, err: String(e && e.message ? e.message : e) };
  });
})();
`
	if _, err := vm.RunString(harness); err != nil {
		t.Fatalf("goja execution failed: %v", err)
	}
	resVal := vm.Get("__testResult")
	resObj := resVal.ToObject(vm)
	if !resObj.Get("done").ToBoolean() {
		t.Fatalf("async Glide router test did not settle")
	}
	if errVal := resObj.Get("err"); errVal != nil && !goja.IsNull(errVal) && !goja.IsUndefined(errVal) {
		t.Fatalf("Glide router behavior check failed: %s", errVal.String())
	}
}

