/*
Glide — GoStack Zero-Dependency Client-Side Reactivity Engine Subsystem.

Naming Metaphor: Why Glide?
The GoStack Client Reactivity Engine was named Glide because it provides smooth, frictionless
interactivity that "glides" directly across existing DOM elements without the crushing mass or
complexity of Node.js, Webpack, or npm dependencies. Like an ice skater gliding on ice, Glide brings
declarative two-way bindings and animations to the browser effortlessly.

Purpose:
This file contains the Glide client-side reactive directive engine, embedded as a Go
string constant so the entire runtime ships inside the binary — zero HTTP round-trips
to load a JS file.

Philosophy:
Glide is GoStack's browser-side reactivity layer. Like Alpine.js, it works directly
on existing HTML via data attributes. Unlike Alpine, it is purpose-built for GoStack
components and carries zero third-party footprint.
*/
package ui

import (
	"fmt"
	"regexp"
	"strings"
)

// GlideJS is the Glide reactive directive engine runtime, injected into every
// GoStack page via WriteMasterAssetBlock. It is written as a pure JavaScript IIFE
// with zero external dependencies and works in any modern browser.
const GlideJS = `
(function(global) {
    'use strict';

    let globalComponentId = 0;
    const customDirectives = {};
    const customMagics = {};
    const componentRegistry = {};

    // ── Global Reactive Stores ────────────────────────────────────────────────

    const globalCallbacks = new Set();
    const rawStores = {};
    const globalStores = makeReactive(rawStores, function() {
        globalCallbacks.forEach(function(cb) { cb(); });
    });

    const registerStore = function(name, value) {
        if (value === undefined) {
            return globalStores[name];
        }
        globalStores[name] = makeReactive(value, function() {
            globalCallbacks.forEach(function(cb) { cb(); });
        });
        return globalStores[name];
    };

    function destroyNode(node) {
        if (node._glideCleanups) {
            node._glideCleanups.forEach(function(c) { c(); });
        }
        if (node.nodeType === 1 && node.children) {
            Array.from(node.children).forEach(destroyNode);
        }
        if (node.parentNode) {
            node.parentNode.removeChild(node);
        }
    }

    // ── Expression Helpers ────────────────────────────────────────────────────

    // ── Safe Expression Parser & Evaluator (SEC-40) ──────────────────────────

    const FORBIDDEN_IDENTIFIERS = new Set([
        'window', 'document', 'global', 'globalThis', 'top', 'parent', 'self',
        'Function', 'eval', 'constructor', '__proto__', 'prototype',
        'XMLHttpRequest', 'fetch', 'WebSocket', 'localStorage', 'sessionStorage',
        'cookie', 'alert'
    ]);

    function isSafeAttribute(name, value) {
        const lowerName = String(name || '').toLowerCase().trim();
        if (lowerName.startsWith('on')) {
            console.warn('[Glide Security] Direct binding of event handler attribute "' + name + '" is blocked.');
            return false;
        }
        if (lowerName === 'href' || lowerName === 'src' || lowerName === 'action' || lowerName === 'formaction') {
            const strVal = String(value || '').trim().toLowerCase();
            if (strVal.startsWith('javascript:') || strVal.startsWith('vbscript:') || strVal.startsWith('data:text/html')) {
                console.warn('[Glide Security] Dangerous URL scheme blocked on attribute "' + name + '": ' + value);
                return false;
            }
        }
        return true;
    }

    function getPath(obj, path) {
        if (!obj || !path) return undefined;
        let clean = String(path).trim();
        if (clean.startsWith('.')) clean = clean.slice(1);
        const parts = clean.split('.');
        let current = obj;
        for (let i = 0; i < parts.length; i++) {
            if (current === null || current === undefined) return undefined;
            const key = parts[i];
            if (FORBIDDEN_IDENTIFIERS.has(key)) {
                console.error('[Glide Security] Access to forbidden property "' + key + '" denied.');
                return undefined;
            }
            current = current[key];
        }
        return current;
    }

    function splitTopLevel(str, delimiter) {
        const parts = [];
        let current = '';
        let depth = 0;
        let inSingle = false;
        let inDouble = false;
        const dLen = delimiter.length;

        for (let i = 0; i < str.length; i++) {
            const ch = str[i];
            if (ch === "'" && !inDouble) inSingle = !inSingle;
            else if (ch === '"' && !inSingle) inDouble = !inDouble;
            else if (!inSingle && !inDouble) {
                if (ch === '(' || ch === '[' || ch === '{') depth++;
                else if (ch === ')' || ch === ']' || ch === '}') depth--;
                else if (depth === 0 && str.slice(i, i + dLen) === delimiter) {
                    parts.push(current.trim());
                    current = '';
                    i += dLen - 1;
                    continue;
                }
            }
            current += ch;
        }
        if (current.trim() !== '') {
            parts.push(current.trim());
        }
        return parts;
    }

    function evaluate(expr, scope, extra) {
        if (!expr) return undefined;
        const trimmed = String(expr).trim();
        if (trimmed === '') return undefined;

        // Handle filter chains: expr | filter(arg1, arg2)
        if (trimmed.includes('|') && !trimmed.includes('||')) {
            const pipes = splitTopLevel(trimmed, '|');
            if (pipes.length > 1) {
                let res = evaluate(pipes[0], scope, extra);
                for (let i = 1; i < pipes.length; i++) {
                    const filterCall = pipes[i].trim();
                    res = applyFilterCall(res, filterCall, scope, extra);
                }
                return res;
            }
        }

        // Logical OR: a || b
        const orParts = splitTopLevel(trimmed, '||');
        if (orParts.length > 1) {
            for (let i = 0; i < orParts.length; i++) {
                const val = evaluate(orParts[i], scope, extra);
                if (val) return val;
            }
            return evaluate(orParts[orParts.length - 1], scope, extra);
        }

        // Logical AND: a && b
        const andParts = splitTopLevel(trimmed, '&&');
        if (andParts.length > 1) {
            for (let i = 0; i < andParts.length; i++) {
                const val = evaluate(andParts[i], scope, extra);
                if (!val) return val;
            }
            return evaluate(andParts[andParts.length - 1], scope, extra);
        }

        // Negation: !expr
        if (trimmed.startsWith('!')) {
            return !evaluate(trimmed.slice(1).trim(), scope, extra);
        }

        // Comparisons
        const cmpOps = ['===', '!==', '==', '!=', '>=', '<=', '>', '<'];
        for (let i = 0; i < cmpOps.length; i++) {
            const op = cmpOps[i];
            const parts = splitTopLevel(trimmed, op);
            if (parts.length === 2) {
                const left = evaluate(parts[0], scope, extra);
                const right = evaluate(parts[1], scope, extra);
                switch(op) {
                    case '===': return left === right;
                    case '!==': return left !== right;
                    case '==': return left == right;
                    case '!=': return left != right;
                    case '>=': return left >= right;
                    case '<=': return left <= right;
                    case '>': return left > right;
                    case '<': return left < right;
                }
            }
        }

        // Simple arithmetic (+, -)
        const addParts = splitTopLevel(trimmed, '+');
        if (addParts.length > 1) {
            return addParts.map(function(p) { return evaluate(p, scope, extra); }).reduce(function(a, b) { return a + b; });
        }

        // String literals: "..." or '...'
        if ((trimmed.startsWith('"') && trimmed.endsWith('"')) || (trimmed.startsWith("'") && trimmed.endsWith("'"))) {
            return trimmed.slice(1, -1);
        }

        // Number literal
        if (/^-?[0-9]+(?:\.[0-9]+)?$/.test(trimmed)) {
            return Number(trimmed);
        }

        // Boolean & Null literals
        if (trimmed === 'true') return true;
        if (trimmed === 'false') return false;
        if (trimmed === 'null') return null;
        if (trimmed === 'undefined') return undefined;

        // Object literal: { a: 1, b: 2 }
        if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
            return parseObjectLiteral(trimmed, scope, extra);
        }

        // Array literal: [1, 2, 3]
        if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
            const inner = trimmed.slice(1, -1).trim();
            if (inner === '') return [];
            return splitTopLevel(inner, ',').map(function(item) { return evaluate(item, scope, extra); });
        }

        // Method call: foo(bar, baz)
        if (trimmed.includes('(') && trimmed.endsWith(')')) {
            const parenIdx = trimmed.indexOf('(');
            const targetPath = trimmed.slice(0, parenIdx).trim();
            const argsStr = trimmed.slice(parenIdx + 1, -1).trim();
            const args = argsStr === '' ? [] : splitTopLevel(argsStr, ',').map(function(a) { return evaluate(a, scope, extra); });

            // Function lookup
            let fn = undefined;
            let thisCtx = scope;
            if (targetPath.includes('.')) {
                const lastDot = targetPath.lastIndexOf('.');
                const objPath = targetPath.slice(0, lastDot);
                const method = targetPath.slice(lastDot + 1);
                thisCtx = resolveIdentifier(objPath, scope, extra);
                if (thisCtx && typeof thisCtx[method] === 'function') {
                    fn = thisCtx[method];
                }
            } else {
                fn = resolveIdentifier(targetPath, scope, extra);
            }

            if (typeof fn === 'function') {
                try {
                    return fn.apply(thisCtx, args);
                } catch(e) {
                    console.error('[Glide] Error executing method "' + targetPath + '":', e);
                    return undefined;
                }
            }
            return undefined;
        }

        // Identifier or Property Path: e.g. .title, user.name, $refs.btn
        return resolveIdentifier(trimmed, scope, extra);
    }

    function resolveIdentifier(path, scope, extra) {
        if (!path) return undefined;
        let clean = String(path).trim();
        if (clean.startsWith('.')) clean = clean.slice(1);

        const firstPart = clean.split('.')[0].split('[')[0];
        if (FORBIDDEN_IDENTIFIERS.has(firstPart)) {
            console.error('[Glide Security] Access to forbidden property "' + firstPart + '" denied.');
            return undefined;
        }

        if (extra && firstPart in extra) {
            return getPath(extra, clean);
        }
        if (scope && (firstPart in scope || scope[firstPart] !== undefined)) {
            return getPath(scope, clean);
        }
        return undefined;
    }

    function applyFilterCall(val, filterStr, scope, extra) {
        let filterName = filterStr;
        let args = [val];
        if (filterStr.includes('(') && filterStr.endsWith(')')) {
            const pIdx = filterStr.indexOf('(');
            filterName = filterStr.slice(0, pIdx).trim();
            const aStr = filterStr.slice(pIdx + 1, -1).trim();
            if (aStr !== '') {
                const evaluatedArgs = splitTopLevel(aStr, ',').map(function(a) { return evaluate(a, scope, extra); });
                args = args.concat(evaluatedArgs);
            }
        }
        // Registered filters
        if (customDirectives[filterName] && typeof customDirectives[filterName] === 'function') {
            return customDirectives[filterName].apply(null, args);
        }
        // Built-in basic filters
        if (filterName === 'truncate') {
            const maxLen = args[1] || 30;
            const str = String(val || '');
            return str.length > maxLen ? str.slice(0, maxLen) + '...' : str;
        }
        if (filterName === 'upper' || filterName === 'uppercase') {
            return String(val || '').toUpperCase();
        }
        if (filterName === 'lower' || filterName === 'lowercase') {
            return String(val || '').toLowerCase();
        }
        if (filterName === 'slugify') {
            return String(val || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/(^-|-$)/g, '');
        }
        return val;
    }

    function execute(stmt, scope, extra) {
        if (!stmt) return;
        const trimmed = String(stmt).trim();
        if (trimmed === '') return;

        // Chain of statements separated by semicolons
        const statements = splitTopLevel(trimmed, ';');
        for (let s = 0; s < statements.length; s++) {
            const st = statements[s].trim();
            if (!st) continue;

            if (st.includes('++')) {
                const target = st.replace('++', '').trim();
                const cur = Number(resolveIdentifier(target, scope, extra)) || 0;
                setPath(scope, target, cur + 1);
            } else if (st.includes('--')) {
                const target = st.replace('--', '').trim();
                const cur = Number(resolveIdentifier(target, scope, extra)) || 0;
                setPath(scope, target, cur - 1);
            } else if (st.includes('+=') && !st.includes('==')) {
                const parts = splitTopLevel(st, '+=');
                if (parts.length === 2) {
                    const target = parts[0].trim();
                    const val = evaluate(parts[1], scope, extra);
                    const cur = resolveIdentifier(target, scope, extra);
                    setPath(scope, target, (cur || 0) + val);
                }
            } else if (st.includes('=') && !st.includes('==') && !st.includes('!=') && !st.includes('<=') && !st.includes('>=') && !st.includes('=>')) {
                const parts = splitTopLevel(st, '=');
                if (parts.length === 2) {
                    const target = parts[0].trim();
                    const val = evaluate(parts[1], scope, extra);
                    setPath(scope, target, val);
                }
            } else {
                evaluate(st, scope, extra);
            }
        }
    }

    function parseObjectLiteral(str, scope, extra) {
        const inner = str.slice(1, -1).trim();
        if (inner === '') return {};
        const entries = splitTopLevel(inner, ',');
        const res = {};
        for (let i = 0; i < entries.length; i++) {
            const entry = entries[i];
            const colonIdx = entry.indexOf(':');
            if (colonIdx !== -1) {
                let key = entry.slice(0, colonIdx).trim();
                if ((key.startsWith('"') && key.endsWith('"')) || (key.startsWith("'") && key.endsWith("'"))) {
                    key = key.slice(1, -1);
                }
                if (key === '__proto__' || key === 'constructor' || key === 'prototype') {
                    continue;
                }
                const valStr = entry.slice(colonIdx + 1).trim();
                res[key] = evaluate(valStr, scope, extra);
            }
        }
        return res;
    }

    function parseData(expr, context) {
        if (!expr) return {};
        const trimmed = String(expr).trim();
        if (trimmed === '' || trimmed === '{}') return {};

        if (componentRegistry[trimmed]) {
            const def = componentRegistry[trimmed];
            return typeof def.data === 'function' ? def.data() : (def.data || {});
        }

        try {
            return JSON.parse(trimmed);
        } catch(e) {}

        try {
            return parseObjectLiteral(trimmed, context, {});
        } catch(e) {
            console.error('[Glide] Failed to parse gs-data:', expr, e);
            return {};
        }
    }

    // ── Nested Property Helper ────────────────────────────────────────────────

    function setPath(obj, path, value) {
        if (!obj || typeof obj !== 'object') return;
        const parts = path.split('.');
        let current = obj;
        for (let i = 0; i < parts.length - 1; i++) {
            const part = parts[i];
            if (part === '__proto__' || part === 'constructor' || part === 'prototype') {
                return;
            }
            if (current[part] === undefined) {
                current[part] = {};
            }
            current = current[part];
            if (!current || typeof current !== 'object') return;
        }
        const last = parts[parts.length - 1];
        if (last === '__proto__' || last === 'constructor' || last === 'prototype') {
            return;
        }
        current[last] = value;
    }

    // ── Reactivity via Proxy & Array Trapping ─────────────────────────────────

    function makeReactive(obj, callback) {
        if (Array.isArray(obj)) {
            const arrayMethods = ['push', 'pop', 'shift', 'unshift', 'splice', 'sort', 'reverse'];
            arrayMethods.forEach(function(method) {
                const original = Array.prototype[method];
                Object.defineProperty(obj, method, {
                    value: function() {
                        const args = Array.prototype.slice.call(arguments);
                        for (let i = 0; i < args.length; i++) {
                            if (args[i] !== null && typeof args[i] === 'object') {
                                args[i] = makeReactive(args[i], callback);
                            }
                        }
                        const result = original.apply(this, args);
                        callback();
                        return result;
                    }
                });
            });
            for (let i = 0; i < obj.length; i++) {
                if (obj[i] !== null && typeof obj[i] === 'object') {
                    obj[i] = makeReactive(obj[i], callback);
                }
            }
            return obj;
        }
        return new Proxy(obj, {
            set: function(target, key, value) {
                target[key] = value;
                callback();
                return true;
            },
            get: function(target, key) {
                const val = target[key];
                if (typeof key === 'string' && key.startsWith('$')) return val;
                if (val !== null && typeof val === 'object') {
                    return makeReactive(val, callback);
                }
                return val;
            }
        });
    }

    // ── Scope Boundary Check ──────────────────────────────────────────────────
    // Returns true only if el's nearest [gs-data] ancestor IS rootEl.

    function isDirectChild(el, rootEl) {
        let parent = el.parentElement;
        while (parent && parent !== rootEl) {
            if (parent.hasAttribute('gs-data')) return false;
            parent = parent.parentElement;
        }
        return true;
    }

    // ── Scope Traversal & Throttling Helpers ──────────────────────────────────

    function walkScope(el, callback) {
        if (!el || el.nodeType !== 1) return;
        if (el.hasAttribute('gs-ignore')) return;
        callback(el);
        Array.from(el.children).forEach(function(child) {
            if (child.hasAttribute('gs-data')) return;
            if (child.hasAttribute('gs-ignore')) return;
            walkScope(child, callback);
        });
    }

    function debounce(func, wait) {
        let timeout;
        return function() {
            const context = this, args = arguments;
            clearTimeout(timeout);
            timeout = setTimeout(function() {
                func.apply(context, args);
            }, wait);
        };
    }

    function throttle(func, limit) {
        let inThrottle;
        return function() {
            const args = arguments, context = this;
            if (!inThrottle) {
                func.apply(context, args);
                inThrottle = true;
                setTimeout(function() { inThrottle = false; }, limit);
            }
        };
    }

    // ── Transition Support ────────────────────────────────────────────────────

    // Named transition presets. Each preset defines the CSS that drives
    // both the enter (show) and leave (hide) directions.
    const TRANSITION_PRESETS = {
        fade: {
            duration: 250,
            enter: { css: 'opacity 0.25s ease',
                     from: { opacity: '0' },
                     to:   { opacity: '1' } },
            leave: { css: 'opacity 0.25s ease',
                     from: { opacity: '1' },
                     to:   { opacity: '0' } }
        },
        slide: {
            duration: 260,
            enter: { css: 'opacity 0.26s ease, transform 0.26s ease',
                     from: { opacity: '0', transform: 'translateY(-10px)' },
                     to:   { opacity: '1', transform: 'translateY(0)'     } },
            leave: { css: 'opacity 0.26s ease, transform 0.26s ease',
                     from: { opacity: '1', transform: 'translateY(0)'     },
                     to:   { opacity: '0', transform: 'translateY(-10px)' } }
        },
        scale: {
            duration: 220,
            enter: { css: 'opacity 0.22s ease, transform 0.22s ease',
                     from: { opacity: '0', transform: 'scale(0.9)'  },
                     to:   { opacity: '1', transform: 'scale(1)'    } },
            leave: { css: 'opacity 0.22s ease, transform 0.22s ease',
                     from: { opacity: '1', transform: 'scale(1)'    },
                     to:   { opacity: '0', transform: 'scale(0.9)'  } }
        },
        blur: {
            duration: 280,
            enter: { css: 'opacity 0.28s ease, filter 0.28s ease',
                     from: { opacity: '0', filter: 'blur(6px)'  },
                     to:   { opacity: '1', filter: 'blur(0px)'  } },
            leave: { css: 'opacity 0.28s ease, filter 0.28s ease',
                     from: { opacity: '1', filter: 'blur(0px)'  },
                     to:   { opacity: '0', filter: 'blur(6px)'  } }
        },
        fly: {
            duration: 300,
            enter: { css: 'opacity 0.3s ease, transform 0.3s ease',
                     from: { opacity: '0', transform: 'translate(20px, -20px)' },
                     to:   { opacity: '1', transform: 'translate(0, 0)'        } },
            leave: { css: 'opacity 0.3s ease, transform 0.3s ease',
                     from: { opacity: '1', transform: 'translate(0, 0)'        },
                     to:   { opacity: '0', transform: 'translate(20px, -20px)' } }
        }
    };

    // Default when gs-transition has no value (e.g. just gs-transition="")
    const DEFAULT_TRANSITION = TRANSITION_PRESETS.scale;

    function applyTransitionStyles(el, styles) {
        Object.keys(styles).forEach(function(k) { el.style[k] = styles[k]; });
    }

    function clearTransitionStyles(el, styles) {
        Object.keys(styles).forEach(function(k) { el.style.removeProperty(k); });
    }

    // Cancel any running transition on the element
    function cancelTransition(el) {
        if (el._glideTransitionEnd) {
            el.removeEventListener('transitionend', el._glideTransitionEnd);
            el._glideTransitionEnd = null;
        }
        if (el._glideTransitionFallback) {
            clearTimeout(el._glideTransitionFallback);
            el._glideTransitionFallback = null;
        }
    }

    // ── Transition Override Helpers ───────────────────────────────────────────

    function applyTransitionOverrides(el, phase) {
        const hasDur = el.hasAttribute('gs-transition:duration');
        const hasDel = el.hasAttribute('gs-transition:delay');
        const hasEas = el.hasAttribute('gs-transition:easing');
        if (!hasDur && !hasDel && !hasEas) return phase;
        let css = phase.css;
        if (hasDur) {
            const ms = parseInt(el.getAttribute('gs-transition:duration'));
            if (!isNaN(ms)) css = css.replace(/[\d.]+s/g, (ms / 1000) + 's');
        }
        if (hasEas) {
            const eas = el.getAttribute('gs-transition:easing');
            css = css.replace(/\b(ease|ease-in|ease-out|ease-in-out|linear)\b/g, eas);
        }
        if (hasDel) {
            const del = el.getAttribute('gs-transition:delay');
            css = css.split(',').map(function(p) { return p.trim() + ' ' + del; }).join(', ');
        }
        return { css: css, from: phase.from, to: phase.to };
    }

    // Play a CSS transition on el. Applies 'from' styles, forces a reflow,
    // then applies 'to' styles using double-rAF so the browser always paints
    // the 'from' frame before transitioning.
    // onDone() is called when the animation completes (or falls back).
    function playTransition(el, phase, onDone) {
        cancelTransition(el);
        phase = applyTransitionOverrides(el, phase);

        el.style.transition = 'none';
        applyTransitionStyles(el, phase.from);
        el.offsetHeight; // force paint sync

        requestAnimationFrame(function() {
            requestAnimationFrame(function() {
                el.style.transition = phase.css;
                applyTransitionStyles(el, phase.to);

                const cleanup = function() {
                    cancelTransition(el);
                    el.style.transition = '';
                    clearTransitionStyles(el, phase.to);
                    if (onDone) onDone();
                };

                const onEnd = function(e) {
                    if (e.target !== el) return;
                    cleanup();
                };
                el._glideTransitionEnd = onEnd;
                el.addEventListener('transitionend', onEnd);

                // Safety fallback — fires if transitionend never arrives
                const preset = TRANSITION_PRESETS[
                    (el.getAttribute('gs-transition') || '').trim().toLowerCase()
                ] || DEFAULT_TRANSITION;
                el._glideTransitionFallback = setTimeout(function() {
                    cleanup();
                }, (preset.duration || 300) + 100);
            });
        });
    }

    function toggleElement(el, show) {
        const isTransition = el.hasAttribute('gs-transition');

        if (!isTransition) {
            if (show) {
                el.classList.remove('gs-hidden');
                el.style.display = '';
                el.style.visibility = '';
            } else {
                el.classList.add('gs-hidden');
                el.style.display = 'none';
            }
            return;
        }

        const typeName = (el.getAttribute('gs-transition') || '').trim().toLowerCase();
        const preset = TRANSITION_PRESETS[typeName] || DEFAULT_TRANSITION;

        if (show) {
            cancelTransition(el);
            el.classList.remove('gs-hidden');
            el.style.display = '';
            el.style.visibility = '';
            playTransition(el, preset.enter, null);
        } else {
            playTransition(el, preset.leave, function() {
                el.classList.add('gs-hidden');
                el.style.display = 'none';
            });
        }
    }

    // Animate a newly inserted loop clone (enter) if the template carried gs-transition
    function enterClone(clone, template) {
        const typeName = (template.getAttribute('gs-transition') || '').trim().toLowerCase();
        if (!template.hasAttribute('gs-transition')) return;
        if (clone.hasAttribute('gs-transition')) return; // already handled
        clone.setAttribute('gs-transition', typeName);
        const preset = TRANSITION_PRESETS[typeName] || DEFAULT_TRANSITION;
        playTransition(clone, preset.enter, null);
    }

    // Animate a leaving loop clone (leave) then destroy it
    function leaveClone(clone, template) {
        const typeName = (template.getAttribute('gs-transition') || '').trim().toLowerCase();
        if (!template.hasAttribute('gs-transition')) {
            destroyNode(clone);
            return;
        }
        const preset = TRANSITION_PRESETS[typeName] || DEFAULT_TRANSITION;
        playTransition(clone, preset.leave, function() {
            if (clone.parentNode) destroyNode(clone);
        });
    }

    // ── DOM Update Pass ───────────────────────────────────────────────────────

    // Define inside scope to allow hoist functions
    function updateScope(el, data, isRoot) {
        if (!el || el.nodeType !== 1) return;

        // A. Scope Boundary Check (prevent walking into nested components)
        if (!isRoot && el.hasAttribute('gs-data')) return;
        if (el.hasAttribute('gs-ignore')) return;

        // B. gs-if directive (guards child evaluation)
        if (el.hasAttribute('gs-if')) {
            const show = !!evaluate(el.getAttribute('gs-if'), data, { $el: el });
            toggleElement(el, show);
            if (!show) return;
        }

        // C. gs-show directive
        if (el.hasAttribute('gs-show')) {
            const show = !!evaluate(el.getAttribute('gs-show'), data, { $el: el });
            toggleElement(el, show);
        }

        // D. Loop Reconciliation (gs-each)
        if (el.hasAttribute('gs-each')) {
            const expr = el.getAttribute('gs-each');
            const match = expr.match(/^(\w+)(?:,\s*(\w+))?\s+in\s+(.+)$/);
            if (!match) return;

            const itemVar = match[1];
            const indexVar = match[2] || null;
            const listExpr = match[3].trim();
            const list = evaluate(listExpr, data, { $el: el });

            if (!Array.isArray(list)) return;

            // Lazy Compile Loop Blueprint
            if (!el._glidePlaceholder) {
                const placeholder = document.createComment('gs-each:' + expr);
                el.parentNode.insertBefore(placeholder, el);
                
                const template = el.cloneNode(true);
                template.removeAttribute('gs-each');
                
                el._glidePlaceholder = placeholder;
                el._glideTemplate = template;
                el.parentNode.removeChild(el); // Remove original template to stop query pollution
            }

            const placeholder = el._glidePlaceholder;
            const template = el._glideTemplate;

            // Gather active clones
            const oldClones = [];
            let sibling = placeholder.nextSibling;
            while (sibling && sibling._glideClone) {
                oldClones.push(sibling);
                sibling = sibling.nextSibling;
            }

            const oldMap = new Map();
            oldClones.forEach(function(clone, i) {
                const key = clone._glideKey !== undefined ? clone._glideKey : String(i);
                oldMap.set(key, clone);
            });

            let keyExpr = null;
            if (template.hasAttribute(':key')) {
                keyExpr = template.getAttribute(':key');
            } else if (template.hasAttribute('gs-bind:key')) {
                keyExpr = template.getAttribute('gs-bind:key');
            }

            // FLIP Animation: Record initial positions
            const isFlip = el.hasAttribute('gs-animate') && el.getAttribute('gs-animate').toLowerCase() === 'flip';
            const firstRects = isFlip ? new Map() : null;
            if (isFlip) {
                oldClones.forEach(function(clone) {
                    firstRects.set(clone._glideKey, clone.getBoundingClientRect());
                });
            }

            let lastNode = placeholder;
            const newKeys = new Set();

            list.forEach(function(item, idx) {
                const itemScope = Object.create(data);
                itemScope[itemVar] = item;
                if (indexVar) itemScope[indexVar] = idx;

                let key = String(idx);
                if (keyExpr) {
                    const rawKey = evaluate(keyExpr, itemScope, { $el: template });
                    key = (rawKey !== null && rawKey !== undefined) ? String(rawKey) : String(idx);
                }

                newKeys.add(key);

                let clone = oldMap.get(key);
                if (clone) {
                    oldMap.delete(key);
                    clone._glideScope = itemScope;
                    updateScopeDirectivesOnly(clone, itemScope);
                } else {
                    clone = template.cloneNode(true);
                    clone.removeAttribute(':key');
                    clone.removeAttribute('gs-bind:key');
                    clone._glideClone = true;
                    clone._glideKey = key;
                    clone._glideNew = true;
                    clone._glideScope = itemScope;
                    updateScopeDirectivesOnly(clone, itemScope);
                }

                // Focus-Preserved Move
                if (lastNode.nextSibling !== clone) {
                    const activeEl = document.activeElement;
                    const activeInside = clone.contains(activeEl);
                    let selectionStart = null, selectionEnd = null;

                    if (activeInside && typeof activeEl.selectionStart === 'number') {
                        selectionStart = activeEl.selectionStart;
                        selectionEnd = activeEl.selectionEnd;
                    }

                    placeholder.parentNode.insertBefore(clone, lastNode.nextSibling);

                    if (activeInside && document.activeElement !== activeEl) {
                        activeEl.focus();
                        if (selectionStart !== null) {
                            activeEl.setSelectionRange(selectionStart, selectionEnd);
                        }
                    }
                }

                // Play enter animation on first-time inserts
                if (clone._glideNew) {
                    clone._glideNew = false;
                    enterClone(clone, template);
                }

                lastNode = clone;
            });

            oldClones.forEach(function(clone) {
                if (!newKeys.has(clone._glideKey)) {
                    leaveClone(clone, template);
                }
            });

            // FLIP Animation: Animate from old to new positions
            if (isFlip && firstRects) {
                let flipNode = placeholder.nextSibling;
                while (flipNode && flipNode._glideClone) {
                    (function(node) {
                        const first = firstRects.get(node._glideKey);
                        if (first) {
                            const last = node.getBoundingClientRect();
                            const dx = first.left - last.left;
                            const dy = first.top - last.top;
                            if (dx !== 0 || dy !== 0) {
                                node.style.transform = 'translate(' + dx + 'px, ' + dy + 'px)';
                                node.style.transition = 'none';
                                node.offsetHeight;
                                requestAnimationFrame(function() {
                                    node.style.transition = 'transform 0.3s ease';
                                    node.style.transform = '';
                                    const onEnd = function() {
                                        node.style.transition = '';
                                        node.removeEventListener('transitionend', onEnd);
                                    };
                                    node.addEventListener('transitionend', onEnd);
                                });
                            }
                        }
                    })(flipNode);
                    flipNode = flipNode.nextSibling;
                }
            }

            return; // Stopped: Clones evaluation handled internally
        }

        // E. Evaluate Directives on el
        updateDirectivesOnNode(el, data);

        // F. Walk children
        Array.from(el.children).forEach(function(child) {
            if (child.hasAttribute('gs-ignore')) return;
            updateScope(child, data, false);
        });
    }

    function updateScopeDirectivesOnly(el, data) {
        updateDirectivesOnNode(el, data);
        Array.from(el.children).forEach(function(child) {
            if (child.hasAttribute('gs-data')) return;
            if (child.hasAttribute('gs-ignore')) return;
            updateScope(child, data, false);
        });
    }

    function updateDirectivesOnNode(el, data) {
        if (el.hasAttribute('gs-text')) {
            const r = evaluate(el.getAttribute('gs-text'), data, { $el: el });
            if (r !== undefined && r !== null) el.textContent = String(r);
        }
        if (el.hasAttribute('gs-raw')) {
            const r = evaluate(el.getAttribute('gs-raw'), data, { $el: el });
            if (r !== undefined && r !== null) el.innerHTML = String(r);
        } else if (el.hasAttribute('gs-html')) {
            console.warn('[Glide Security] "gs-html" writes raw unescaped HTML. Use with caution or prefer "gs-text".');
            const r = evaluate(el.getAttribute('gs-html'), data, { $el: el });
            if (r !== undefined && r !== null) el.innerHTML = String(r);
        }
        if (el.hasAttribute('gs-class')) {
            const classMap = evaluate(el.getAttribute('gs-class'), data, { $el: el });
            if (classMap && typeof classMap === 'object') {
                Object.entries(classMap).forEach(function(entry) {
                    el.classList.toggle(entry[0], !!entry[1]);
                });
            }
        }
        if (el.hasAttribute('gs-attr')) {
            const attrMap = evaluate(el.getAttribute('gs-attr'), data, { $el: el });
            if (attrMap && typeof attrMap === 'object') {
                Object.entries(attrMap).forEach(function(entry) {
                    if (isSafeAttribute(entry[0], entry[1])) {
                        el.setAttribute(entry[0], entry[1]);
                    }
                });
            }
        }
        if (el.hasAttribute('gs-effect')) {
            evaluate(el.getAttribute('gs-effect'), data, { $el: el });
        }
        if (el.hasAttribute('gs-model')) {
            const key = el.getAttribute('gs-model');
            const val = evaluate(key, data, { $el: el });
            if (val !== undefined) {
                if (el.type === 'checkbox') {
                    el.checked = !!val;
                } else if (el.tagName === 'SELECT') {
                    el.value = String(val);
                } else {
                    if (document.activeElement !== el) {
                        el.value = String(val);
                    }
                }
            }
        }

        // Dynamic attribute bindings (:attr)
        el._glide_last_bind = el._glide_last_bind || {};
        Array.from(el.attributes).forEach(function(attr) {
            const name = attr.name;
            const isBind = name.startsWith('gs-bind:') || name.startsWith(':');
            if (!isBind) return;

            const attrName = name.startsWith('gs-bind:') ? name.slice(8) : name.slice(1);
            const expr = attr.value;
            const val = evaluate(expr, data, { $el: el });

            if (el._glide_last_bind[name] === val) return;
            el._glide_last_bind[name] = val;

            if (attrName === 'class') {
                if (el._glideInitialClass === undefined) {
                    el._glideInitialClass = el.className || '';
                }
                if (val && typeof val === 'object' && !Array.isArray(val)) {
                    el.className = el._glideInitialClass;
                    Object.entries(val).forEach(function(entry) {
                        el.classList.toggle(entry[0], !!entry[1]);
                    });
                } else if (Array.isArray(val)) {
                    el.className = (el._glideInitialClass + ' ' + val.filter(Boolean).join(' ')).trim();
                } else if (typeof val === 'string') {
                    el.className = (el._glideInitialClass + ' ' + val).trim();
                }
            } else if (attrName === 'style') {
                if (el._glideInitialStyle === undefined) {
                    el._glideInitialStyle = el.getAttribute('style') || '';
                }
                el._glideLastStyleKeys = el._glideLastStyleKeys || [];
                el._glideLastStyleKeys.forEach(function(k) { el.style.removeProperty(k); });

                const newStyleKeys = [];
                const applyStyleObj = function(obj) {
                    Object.entries(obj).forEach(function(entry) {
                        const styleName = entry[0].replace(/([a-z0-9]|(?=[A-Z]))([A-Z])/g, '$1-$2').toLowerCase();
                        el.style.setProperty(styleName, String(entry[1]));
                        newStyleKeys.push(styleName);
                    });
                };

                if (val && typeof val === 'object' && !Array.isArray(val)) {
                    applyStyleObj(val);
                    el._glideLastStyleKeys = newStyleKeys;
                } else if (Array.isArray(val)) {
                    val.forEach(function(styleObj) {
                        if (styleObj && typeof styleObj === 'object') applyStyleObj(styleObj);
                    });
                    el._glideLastStyleKeys = newStyleKeys;
                } else if (typeof val === 'string') {
                    el.setAttribute('style', (el._glideInitialStyle + '; ' + val).trim());
                    el._glideLastStyleKeys = [];
                }
            } else {
                if (!isSafeAttribute(attrName, val)) {
                    return;
                }
                if (attrName === 'checked' && 'checked' in el) {
                    el.checked = !!val;
                } else if (attrName === 'value' && 'value' in el) {
                    el.value = (val === null || val === undefined) ? '' : String(val);
                }
                if (val === false || val === null || val === undefined) {
                    el.removeAttribute(attrName);
                } else {
                    el.setAttribute(attrName, String(val));
                }
            }
        });

        // Custom directives (registered via Glide.directive)
        Object.keys(customDirectives).forEach(function(name) {
            const attrName = 'gs-' + name;
            if (el.hasAttribute(attrName)) {
                const expr = el.getAttribute(attrName);
                try {
                    customDirectives[name](el, {
                        expression: expr,
                        evaluate: function(e) { return evaluate(e || expr, data, { $el: el }); },
                        scope: data
                    });
                } catch(e) { console.error('[Glide] Custom directive error:', e); }
            }
        });
    }

    // ── Event Binding ─────────────────────────────────────────────────────────

    function bindEvents(rootEl, reactive, refs) {
        walkScope(rootEl, function(el) {
            // 1. gs-model two-way binding
            if (el.hasAttribute('gs-model')) {
                const key = el.getAttribute('gs-model');
                const boundKey = '_glide_bound_gs_model_' + key;
                if (!el[boundKey]) {
                    el[boundKey] = true;
                    const eventType = (el.type === 'checkbox' || el.tagName === 'SELECT') ? 'change' : 'input';
                    el.addEventListener(eventType, function() {
                        let val;
                        if (el.type === 'checkbox') {
                            val = el.checked;
                        } else if (el.type === 'number' || el.type === 'range') {
                            val = parseFloat(el.value);
                        } else {
                            val = el.value;
                        }
                        
                        // Resolve scope dynamically
                        let currentScope = reactive;
                        let p = el;
                        while (p) {
                            if (p._glideScope) {
                                currentScope = p._glideScope;
                                break;
                            }
                            p = p.parentElement;
                        }
                        setPath(currentScope, key, val);
                    });
                }
            }

            // 2. Generic Event Listeners: gs-on:event or @event
            Array.from(el.attributes).forEach(function(attr) {
                const name = attr.name;
                const isEvent = name.startsWith('gs-on:') || name.startsWith('@');
                if (!isEvent) return;

                const boundKey = '_glide_bound_event_' + name;
                if (el[boundKey]) return;
                el[boundKey] = true;

                const rawEvent = name.startsWith('gs-on:') ? name.slice(6) : name.slice(1);
                const parts = rawEvent.split('.');
                const eventName = parts[0];
                const modifiers = parts.slice(1);
                const stmt = attr.value;

                let listener = function(e) {
                    // System modifier key filters
                    if (modifiers.includes('ctrl') && !e.ctrlKey) return;
                    if (modifiers.includes('shift') && !e.shiftKey) return;
                    if (modifiers.includes('alt') && !e.altKey) return;
                    if (modifiers.includes('meta') && !e.metaKey) return;

                    // Event flow controls
                    if (modifiers.includes('stop')) e.stopPropagation();
                    if (modifiers.includes('prevent')) e.preventDefault();
                    if (modifiers.includes('self') && e.target !== el) return;
                    if (modifiers.includes('outside')) {
                        if (el.contains(e.target) || el.offsetWidth === 0 || el.offsetHeight === 0) return;
                    }

                    // Key filters for keyboard events (e.g. @keyup.escape, @keydown.enter)
                    if (eventName.startsWith('key')) {
                        const keyFilter = modifiers.find(function(m) {
                            if (m.match(/^\d+/) || m.endsWith('ms')) return false; // exclude debounce/throttle durations
                            return !['ctrl', 'shift', 'alt', 'meta', 'stop', 'prevent', 'self', 'once', 'window', 'document', 'outside', 'debounce', 'throttle', 'passive', 'capture'].includes(m);
                        });
                        if (keyFilter) {
                            let checkKey = keyFilter.toLowerCase();
                            let eventKey = e.key.toLowerCase();
                            if (checkKey === 'escape') checkKey = 'esc';
                            if (eventKey === 'escape') eventKey = 'esc';
                            if (checkKey === 'space') checkKey = ' ';
                            if (eventKey === ' ') eventKey = 'space';
                            
                            if (eventKey !== checkKey) return;
                        }
                    }

                    // Resolve scope dynamically
                    let currentScope = reactive;
                    let p = el;
                    while (p) {
                        if (p._glideScope) {
                            currentScope = p._glideScope;
                            break;
                        }
                        p = p.parentElement;
                    }

                    execute(stmt, currentScope, { $event: e, event: e, $el: el, $refs: refs });
                };

                // Debounce / Throttle wraps
                if (modifiers.includes('debounce')) {
                    const debounceIdx = modifiers.indexOf('debounce');
                    let ms = 250;
                    if (debounceIdx + 1 < modifiers.length) {
                        const potentialMs = parseInt(modifiers[debounceIdx + 1]);
                        if (!isNaN(potentialMs)) ms = potentialMs;
                    }
                    listener = debounce(listener, ms);
                } else if (modifiers.includes('throttle')) {
                    const throttleIdx = modifiers.indexOf('throttle');
                    let ms = 250;
                    if (throttleIdx + 1 < modifiers.length) {
                        const potentialMs = parseInt(modifiers[throttleIdx + 1]);
                        if (!isNaN(potentialMs)) ms = potentialMs;
                    }
                    listener = throttle(listener, ms);
                }

                // Native listener options
                const options = {};
                if (modifiers.includes('passive')) options.passive = true;
                if (modifiers.includes('capture')) options.capture = true;
                if (modifiers.includes('once')) options.once = true;

                // Bind targets & Cleanup tracking
                el._glideCleanups = el._glideCleanups || [];
                if (modifiers.includes('window')) {
                    window.addEventListener(eventName, listener, options);
                    el._glideCleanups.push(function() { window.removeEventListener(eventName, listener, options); });
                } else if (modifiers.includes('document')) {
                    document.addEventListener(eventName, listener, options);
                    el._glideCleanups.push(function() { document.removeEventListener(eventName, listener, options); });
                } else if (modifiers.includes('outside')) {
                    document.addEventListener('click', listener, options);
                    el._glideCleanups.push(function() { document.removeEventListener('click', listener, options); });
                } else {
                    el.addEventListener(eventName, listener, options);
                }
            });

            // 3. Backward compatibility triggers
            if (el.hasAttribute('gs-click') && !el._glideClick) {
                el._glideClick = true;
                const stmt = el.getAttribute('gs-click');
                el.addEventListener('click', function(e) {
                    let currentScope = reactive;
                    let p = el;
                    while (p) {
                        if (p._glideScope) {
                            currentScope = p._glideScope;
                            break;
                        }
                        p = p.parentElement;
                    }
                    execute(stmt, currentScope, { $event: e, event: e, $el: el, $refs: refs });
                });
            }
            if (el.hasAttribute('gs-submit') && !el._glideSubmit) {
                el._glideSubmit = true;
                const stmt = el.getAttribute('gs-submit');
                el.addEventListener('submit', function(e) {
                    e.preventDefault();
                    let currentScope = reactive;
                    let p = el;
                    while (p) {
                        if (p._glideScope) {
                            currentScope = p._glideScope;
                            break;
                        }
                        p = p.parentElement;
                    }
                    execute(stmt, currentScope, { $event: e, event: e, $el: el, $refs: refs });
                });
            }
            if (el.hasAttribute('gs-change') && !el._glideChange) {
                el._glideChange = true;
                const stmt = el.getAttribute('gs-change');
                el.addEventListener('change', function(e) {
                    let currentScope = reactive;
                    let p = el;
                    while (p) {
                        if (p._glideScope) {
                            currentScope = p._glideScope;
                            break;
                        }
                        p = p.parentElement;
                    }
                    execute(stmt, currentScope, { $event: e, event: e, $el: el, $refs: refs });
                });
            }
        });
    }

    // ── Scope Initializer ─────────────────────────────────────────────────────

    function initScope(rootEl) {
        const canPersist = rootEl.hasAttribute('gs-persist');
        const persistedKeys = {};
        const teleportedElements = [];
        
        const extraContext = {
            persist: function(key, defaultValue) {
                if (!canPersist) return defaultValue;
                persistedKeys[key] = true;
                const storageKey = 'gs_persist_' + key;
                try {
                    const saved = localStorage.getItem(storageKey);
                    if (saved !== null) {
                        try { return JSON.parse(saved); } catch(e) { localStorage.removeItem(storageKey); return defaultValue; }
                    }
                    localStorage.setItem(storageKey, JSON.stringify(defaultValue));
                } catch(e) {}
                return defaultValue;
            }
        };

        const plainData = rootEl._glideComponentData || parseData(rootEl.getAttribute('gs-data'), extraContext);
        delete rootEl._glideComponentData;

        // Scan references
        const refs = {};
        rootEl.querySelectorAll('[gs-ref]').forEach(function(el) {
            if (!isDirectChild(el, rootEl)) return;
            refs[el.getAttribute('gs-ref')] = el;
        });
        if (rootEl.hasAttribute('gs-ref')) {
            refs[rootEl.getAttribute('gs-ref')] = rootEl;
        }

        const extraExec = {
            $refs: refs,
            $dispatch: function(name, detail) {
                rootEl.dispatchEvent(new CustomEvent(name, { bubbles: true, detail: detail }));
            }
        };

        const watchersList = [];
        const nextTickQueue = [];

        const $watch = function(expr, callback) {
            watchersList.push({
                expr: expr,
                callback: callback,
                lastVal: evaluate(expr, reactive)
            });
        };

        const $nextTick = function(callback) {
            if (pending) {
                nextTickQueue.push(callback);
            } else {
                Promise.resolve().then(callback);
            }
        };

        let pending = false;

        function scheduleUpdate() {
            if (pending) return;
            pending = true;
            requestAnimationFrame(function() {
                pending = false;
                
                // Save persisted keys to localStorage only if opt-in gs-persist is present
                if (canPersist) {
                    Object.keys(persistedKeys).forEach(function(key) {
                        try {
                            localStorage.setItem('gs_persist_' + key, JSON.stringify(plainData[key]));
                        } catch(e) {}
                    });
                }

                updateScope(rootEl, plainData, true);
                teleportedElements.forEach(function(tel) {
                    updateScope(tel, plainData, false);
                });
                bindEvents(rootEl, reactive, refs);

                // Process reactive watchers post-render
                watchersList.forEach(function(w) {
                    const newVal = evaluate(w.expr, reactive);
                    if (newVal !== w.lastVal) {
                        const oldVal = w.lastVal;
                        w.lastVal = newVal;
                        try { w.callback(newVal, oldVal); } catch(e) { console.error('[Glide] $watch callback error:', e); }
                    }
                });

                // Drain post-render nextTick queue
                while (nextTickQueue.length > 0) {
                    const callback = nextTickQueue.shift();
                    try { callback(); } catch(e) { console.error(e); }
                }
            });
        }

        const reactive = makeReactive(plainData, scheduleUpdate);
        reactive.$refs = refs;
        reactive.$dispatch = extraExec.$dispatch;
        reactive.$watch = $watch;
        reactive.$nextTick = $nextTick;
        reactive.$store = globalStores;
        reactive.$root = rootEl;
        reactive.$data = plainData;
        reactive.$errors = {};

        const compId = ++globalComponentId;
        let idSeq = 0;
        reactive.$id = function(name) {
            return 'glide-' + compId + '-' + (name || (++idSeq));
        };

        reactive.$persist = function(key, defaultValue) {
            if (!canPersist) return defaultValue;
            persistedKeys[key] = true;
            const storageKey = 'gs_persist_' + key;
            try {
                const saved = localStorage.getItem(storageKey);
                if (saved !== null) {
                    try { return JSON.parse(saved); } catch(e) { localStorage.removeItem(storageKey); return defaultValue; }
                }
                localStorage.setItem(storageKey, JSON.stringify(defaultValue));
            } catch(e) {}
            return defaultValue;
        };

        // Custom magics (registered via Glide.magic)
        Object.keys(customMagics).forEach(function(name) {
            Object.defineProperty(reactive, '$' + name, {
                get: function() {
                    try { return customMagics[name](rootEl, reactive); } catch(e) { return undefined; }
                },
                configurable: true
            });
        });

        // Register scheduleUpdate to be triggered when global stores change
        globalCallbacks.add(scheduleUpdate);
        rootEl._glideCleanups = rootEl._glideCleanups || [];
        rootEl._glideCleanups.push(function() {
            globalCallbacks.delete(scheduleUpdate);
        });

        // Initial render & bind
        updateScope(rootEl, plainData, true);
        bindEvents(rootEl, reactive, refs);

        // gs-init Lifecycle
        rootEl.querySelectorAll('[gs-init]').forEach(function(el) {
            if (!isDirectChild(el, rootEl)) return;
            execute(el.getAttribute('gs-init'), reactive, Object.assign({ $el: el }, extraExec));
        });
        if (rootEl.hasAttribute('gs-init')) {
            execute(rootEl.getAttribute('gs-init'), reactive, Object.assign({ $el: rootEl }, extraExec));
        }

        // gs-modelable: bidirectional parent/child property sync
        if (rootEl.hasAttribute('gs-modelable')) {
            const exposedProp = rootEl.getAttribute('gs-modelable');
            let parentScopeEl = rootEl.parentElement;
            while (parentScopeEl && !parentScopeEl._glide) {
                parentScopeEl = parentScopeEl.parentElement;
            }
            if (parentScopeEl && parentScopeEl._glide && rootEl.hasAttribute('gs-model')) {
                const parentProp = rootEl.getAttribute('gs-model');
                const parentData = parentScopeEl._glide.data;
                // Initial sync: parent → child
                const pVal = evaluate(parentProp, parentData);
                if (pVal !== undefined) plainData[exposedProp] = pVal;
                // Watch child → parent
                watchersList.push({
                    expr: exposedProp,
                    callback: function(newVal) { setPath(parentData, parentProp, newVal); },
                    lastVal: plainData[exposedProp]
                });
            }
        }

        // gs-teleport: move element to external target while keeping scope
        rootEl.querySelectorAll('[gs-teleport]').forEach(function(el) {
            if (!isDirectChild(el, rootEl)) return;
            if (el._glideTeleported) return;
            el._glideTeleported = true;
            const target = document.querySelector(el.getAttribute('gs-teleport'));
            if (target) {
                target.appendChild(el);
                teleportedElements.push(el);
            }
        });

        // gs-intersect Observer
        if (typeof IntersectionObserver !== 'undefined') {
            rootEl.querySelectorAll('[gs-intersect]').forEach(function(el) {
                if (!isDirectChild(el, rootEl)) return;
                const observer = new IntersectionObserver(function(entries) {
                    entries.forEach(function(entry) {
                        if (entry.isIntersecting) {
                            execute(el.getAttribute('gs-intersect'), reactive, Object.assign({ $el: el }, extraExec));
                        }
                    });
                });
                observer.observe(el);
            });
            if (rootEl.hasAttribute('gs-intersect')) {
                const observer = new IntersectionObserver(function(entries) {
                    entries.forEach(function(entry) {
                        if (entry.isIntersecting) {
                            execute(rootEl.getAttribute('gs-intersect'), reactive, Object.assign({ $el: rootEl }, extraExec));
                        }
                    });
                });
                observer.observe(rootEl);
            }
        }

        // gs-validate: form validation & AJAX submission
        rootEl.querySelectorAll('form[gs-validate]').forEach(function(form) {
            if (!isDirectChild(form, rootEl)) return;
            if (form._glideValidate) return;
            form._glideValidate = true;
            form.setAttribute('novalidate', '');
            form.addEventListener('submit', function(e) {
                e.preventDefault();
                reactive.$errors = {};
                let isValid = true;
                Array.from(form.elements).forEach(function(input) {
                    if (input.name && !input.checkValidity()) {
                        isValid = false;
                        reactive.$errors[input.name] = input.validationMessage;
                    }
                });
                if (isValid) {
                    const stmt = form.getAttribute('gs-validate');
                    if (stmt) {
                        const fd = new FormData(form);
                        const formObj = {};
                        fd.forEach(function(v, k) { formObj[k] = v; });
                        execute(stmt, reactive, Object.assign({
                            $el: form, $formData: fd, $form: formObj
                        }, extraExec));
                    }
                }
                scheduleUpdate();
            });
        });

        // gs-enhance: Svelte-like seamless progressive AJAX form enhancement
        rootEl.querySelectorAll('form[gs-enhance]').forEach(function(form) {
            if (!isDirectChild(form, rootEl)) return;
            if (form._glideEnhanced) return;
            form._glideEnhanced = true;
            form.addEventListener('submit', function(e) {
                e.preventDefault();
                form.classList.add('gs-submitting');
                const action = form.getAttribute('action') || window.location.href;
                const method = (form.getAttribute('method') || 'POST').toUpperCase();
                const fd = new FormData(form);

                form.dispatchEvent(new CustomEvent('glide:enhance-submit', {
                    bubbles: true,
                    cancelable: true,
                    detail: { form: form, formData: fd }
                }));

                fetch(action, {
                    method: method,
                    body: fd,
                    headers: {
                        'X-Requested-With': 'XMLHttpRequest',
                        'Accept': 'application/json, text/html, */*'
                    }
                }).then(function(res) {
                    const contentType = res.headers.get('content-type') || '';
                    if (contentType.indexOf('application/json') !== -1) {
                        return res.json().then(function(json) {
                            return { isJson: true, ok: res.ok, status: res.status, data: json };
                        });
                    }
                    return res.text().then(function(html) {
                        return { isJson: false, ok: res.ok, status: res.status, html: html };
                    });
                }).then(function(result) {
                    form.classList.remove('gs-submitting');
                    if (result.ok) {
                        if (result.isJson) {
                            if (reactive) {
                                reactive.$lastResponse = result.data;
                            }
                        } else {
                            const targetSelector = form.getAttribute('gs-enhance-target');
                            if (targetSelector) {
                                const target = document.querySelector(targetSelector);
                                if (target) target.innerHTML = result.html;
                            }
                        }
                        form.dispatchEvent(new CustomEvent('glide:enhance-success', {
                            bubbles: true,
                            detail: result
                        }));
                    } else {
                        if (result.isJson && result.data && result.data.errors && reactive) {
                            reactive.$errors = result.data.errors;
                        }
                        form.dispatchEvent(new CustomEvent('glide:enhance-error', {
                            bubbles: true,
                            detail: result
                        }));
                    }
                    scheduleUpdate();
                }).catch(function(err) {
                    form.classList.remove('gs-submitting');
                    form.dispatchEvent(new CustomEvent('glide:enhance-error', {
                        bubbles: true,
                        detail: { error: err }
                    }));
                    scheduleUpdate();
                });
            });
        });

        rootEl._glide = { data: reactive, refresh: scheduleUpdate };
    }

    // ── Bootstrap ─────────────────────────────────────────────────────────────

    function scanAndInit() {
        // Expand registered components (Glide.component)
        Object.keys(componentRegistry).forEach(function(name) {
            document.querySelectorAll(name + ':not([gs-data])').forEach(function(el) {
                if (el._glideComponent) return;
                el._glideComponent = true;
                const def = componentRegistry[name];
                const props = {};
                Array.from(el.attributes).forEach(function(attr) {
                    props[attr.name] = attr.value;
                });
                if (def.template) el.innerHTML = def.template;
                const dataFn = typeof def.data === 'function' ? def.data : function() { return def.data || {}; };
                el._glideComponentData = dataFn(props);
                el.setAttribute('gs-data', '{}');
            });
        });

        document.querySelectorAll('[gs-data]').forEach(function(el) {
            if (!el._glideInit) {
                el._glideInit = true;
                initScope(el);
                el.removeAttribute('gs-cloak');
            }
        });

        // Standalone gs-enhance forms (outside gs-data)
        document.querySelectorAll('form[gs-enhance]:not([gs-data] form)').forEach(function(form) {
            if (form._glideEnhanced) return;
            form._glideEnhanced = true;
            form.addEventListener('submit', function(e) {
                e.preventDefault();
                form.classList.add('gs-submitting');
                const action = form.getAttribute('action') || window.location.href;
                const method = (form.getAttribute('method') || 'POST').toUpperCase();
                const fd = new FormData(form);

                form.dispatchEvent(new CustomEvent('glide:enhance-submit', {
                    bubbles: true,
                    cancelable: true,
                    detail: { form: form, formData: fd }
                }));

                fetch(action, {
                    method: method,
                    body: fd,
                    headers: {
                        'X-Requested-With': 'XMLHttpRequest',
                        'Accept': 'application/json, text/html, */*'
                    }
                }).then(function(res) {
                    const contentType = res.headers.get('content-type') || '';
                    if (contentType.indexOf('application/json') !== -1) {
                        return res.json().then(function(json) {
                            return { isJson: true, ok: res.ok, status: res.status, data: json };
                        });
                    }
                    return res.text().then(function(html) {
                        return { isJson: false, ok: res.ok, status: res.status, html: html };
                    });
                }).then(function(result) {
                    form.classList.remove('gs-submitting');
                    if (result.ok) {
                        const targetSelector = form.getAttribute('gs-enhance-target');
                        if (targetSelector && !result.isJson) {
                            const target = document.querySelector(targetSelector);
                            if (target) target.innerHTML = result.html;
                        }
                        form.dispatchEvent(new CustomEvent('glide:enhance-success', {
                            bubbles: true,
                            detail: result
                        }));
                    } else {
                        form.dispatchEvent(new CustomEvent('glide:enhance-error', {
                            bubbles: true,
                            detail: result
                        }));
                    }
                }).catch(function(err) {
                    form.classList.remove('gs-submitting');
                    form.dispatchEvent(new CustomEvent('glide:enhance-error', {
                        bubbles: true,
                        detail: { error: err }
                    }));
                });
            });
        });
    }

    // ── DOM Morphing Router ───────────────────────────────────────────────────

    const PAGE_CACHE_MAX = 10;
    const PREFETCH_CACHE_MAX = 20;
    const pageCache = new Map();
    const prefetchCache = new Map();
    const inFlightPrefetches = new Map();
    let activeNavController = null;
    let activeNavId = 0;

    function invalidateCache() {
        pageCache.clear();
        prefetchCache.clear();
    }

    if (typeof global.fetch === 'function') {
        const origFetch = global.fetch.bind(global);
        global.fetch = function(input, init) {
            const rawMethod = (init && init.method) || (input && typeof input === 'object' && input.method) || 'GET';
            const method = String(rawMethod).toUpperCase();
            if (method !== 'GET' && method !== 'HEAD') {
                invalidateCache();
            }
            return origFetch(input, init);
        };
    }

    function cacheSetBounded(map, key, val, max) {
        if (map.has(key)) map.delete(key);
        map.set(key, val);
        if (map.size > max) {
            const oldestKey = map.keys().next().value;
            map.delete(oldestKey);
        }
    }

    function fullURLPath(u) {
        return u.pathname + u.search + u.hash;
    }

    function resolveRouteTarget(docRoot, targetName) {
        if (targetName) {
            return docRoot.querySelector('[gs-route-target="' + targetName + '"]');
        }
        return docRoot.querySelector('[gs-route-target]') || docRoot.body;
    }

    function getNavTimeoutMs() {
        const meta = document.querySelector('meta[name="glide-timeout"]');
        if (meta) {
            const parsed = parseInt(meta.getAttribute('content') || '', 10);
            if (!isNaN(parsed) && parsed > 0) return parsed;
        }
        return 10000;
    }

    function ensureProgressBar() {
        let bar = document.getElementById('gs-progress-bar');
        if (!bar && document.body) {
            bar = document.createElement('div');
            bar.id = 'gs-progress-bar';
            bar.className = 'gs-progress-bar';
            bar.setAttribute('aria-hidden', 'true');
            bar.style.cssText = 'position:fixed;top:0;left:0;height:3px;width:0;background:#2563eb;z-index:99999;transition:width 0.2s ease,opacity 0.2s ease;opacity:0;pointer-events:none;';
            document.body.appendChild(bar);
        }
        return bar;
    }

    function showProgressBar() {
        const bar = ensureProgressBar();
        if (bar) {
            bar.style.opacity = '1';
            bar.style.width = '70%';
        }
    }

    function hideProgressBar() {
        const bar = document.getElementById('gs-progress-bar');
        if (bar) {
            bar.style.width = '100%';
            setTimeout(function() {
                bar.style.opacity = '0';
                bar.style.width = '0';
            }, 150);
        }
    }

    function renderNavigationError(targetEl, status, url, targetName, push) {
        const host = document.body || targetEl;
        if (!host) return;
        const existing = document.getElementById('gs-route-error-banner');
        if (existing && existing.parentNode) existing.parentNode.removeChild(existing);

        const wrap = document.createElement('div');
        wrap.id = 'gs-route-error-banner';
        wrap.className = status === 404 ? 'gs-route-error gs-404' : 'gs-route-error';
        wrap.setAttribute('role', 'alert');
        wrap.setAttribute('aria-live', 'polite');
        wrap.style.cssText = 'position:fixed;bottom:16px;right:16px;max-width:420px;background:#1e293b;color:#f8fafc;border:1px solid #475569;border-radius:8px;padding:12px 16px;z-index:99999;box-shadow:0 10px 25px rgba(0,0,0,0.35);';

        const heading = document.createElement('strong');
        heading.style.display = 'block';
        heading.textContent = status === 404 ? '404 Not Found' : (status ? 'Error ' + status : 'Connection Error');
        const msg = document.createElement('p');
        msg.style.cssText = 'margin:6px 0 10px;font-size:14px;';
        msg.textContent = status === 404
            ? 'The requested page could not be found.'
            : 'Unable to load the requested page. Please try again.';

        const actions = document.createElement('div');
        actions.style.cssText = 'display:flex;gap:8px;';
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'gs-retry-btn';
        btn.textContent = 'Retry';
        btn.addEventListener('click', function() {
            if (wrap.parentNode) wrap.parentNode.removeChild(wrap);
            navigate(url, push, null, targetName);
        });
        const dismiss = document.createElement('button');
        dismiss.type = 'button';
        dismiss.className = 'gs-dismiss-btn';
        dismiss.textContent = 'Dismiss';
        dismiss.addEventListener('click', function() {
            if (wrap.parentNode) wrap.parentNode.removeChild(wrap);
        });

        actions.appendChild(btn);
        actions.appendChild(dismiss);
        wrap.appendChild(heading);
        wrap.appendChild(msg);
        wrap.appendChild(actions);
        host.appendChild(wrap);
    }

    function morph(oldNode, newNode) {
        if (oldNode.nodeType !== newNode.nodeType || oldNode.nodeName !== newNode.nodeName) {
            const clone = oldNode.ownerDocument.importNode(newNode, true);
            oldNode.parentNode.replaceChild(clone, oldNode);
            return;
        }

        if (oldNode.nodeType === 3 || oldNode.nodeType === 8) {
            if (oldNode.nodeValue !== newNode.nodeValue) {
                oldNode.nodeValue = newNode.nodeValue;
            }
            return;
        }

        if (oldNode.nodeType === 1) {
            const activeEl = oldNode.ownerDocument.activeElement;

            // Morph attributes
            Array.from(oldNode.attributes).forEach(function(attr) {
                if (!newNode.hasAttribute(attr.name)) {
                    oldNode.removeAttribute(attr.name);
                }
            });
            Array.from(newNode.attributes).forEach(function(attr) {
                if (oldNode.getAttribute(attr.name) !== attr.value) {
                    oldNode.setAttribute(attr.name, attr.value);
                }
            });

            // Sync live form control properties when not actively focused
            if (oldNode !== activeEl) {
                const tag = oldNode.tagName;
                if (tag === 'INPUT' || tag === 'TEXTAREA') {
                    if (oldNode.type === 'checkbox' || oldNode.type === 'radio') {
                        oldNode.checked = newNode.hasAttribute('checked');
                    } else if (newNode.hasAttribute('value') && oldNode.value !== newNode.getAttribute('value')) {
                        oldNode.value = newNode.getAttribute('value');
                    } else if (tag === 'TEXTAREA' && oldNode.value !== newNode.textContent) {
                        oldNode.value = newNode.textContent;
                    }
                } else if (tag === 'OPTION') {
                    oldNode.selected = newNode.hasAttribute('selected');
                }
            }

            // Reconcile children by gs-key first, then position
            const oldChildren = Array.from(oldNode.childNodes);
            const newChildren = Array.from(newNode.childNodes);
            const oldKeyed = new Map();
            const usedOld = new Set();

            oldChildren.forEach(function(child) {
                if (child.nodeType === 1 && child.hasAttribute('gs-key')) {
                    oldKeyed.set(child.getAttribute('gs-key'), child);
                }
            });

            let unkeyedIdx = 0;
            function nextUnkeyedOld() {
                while (unkeyedIdx < oldChildren.length) {
                    const candidate = oldChildren[unkeyedIdx++];
                    if (usedOld.has(candidate)) continue;
                    if (candidate.nodeType === 1 && candidate.hasAttribute('gs-key')) continue;
                    return candidate;
                }
                return null;
            }

            newChildren.forEach(function(newChild, i) {
                let matchedOld = null;
                if (newChild.nodeType === 1 && newChild.hasAttribute('gs-key')) {
                    const key = newChild.getAttribute('gs-key');
                    if (oldKeyed.has(key)) {
                        matchedOld = oldKeyed.get(key);
                    }
                } else {
                    matchedOld = nextUnkeyedOld();
                }

                const refNode = oldNode.childNodes[i] || null;
                if (matchedOld) {
                    usedOld.add(matchedOld);
                    if (matchedOld !== refNode) {
                        oldNode.insertBefore(matchedOld, refNode);
                    }
                    morph(matchedOld, newChild);
                } else {
                    const imported = oldNode.ownerDocument.importNode(newChild, true);
                    oldNode.insertBefore(imported, refNode);
                }
            });

            // Remove any old children that were not matched/reused
            oldChildren.forEach(function(child) {
                if (!usedOld.has(child) && child.parentNode === oldNode) {
                    destroyNode(child);
                }
            });

            if (activeEl && activeEl.isConnected && oldNode.ownerDocument.activeElement !== activeEl && typeof activeEl.focus === 'function') {
                try { activeEl.focus({ preventScroll: true }); } catch(_) {}
            }
        }
    }

    function applyHTMLSwap(html, targetName, finalUrl, push, restoreState) {
        const parser = new DOMParser();
        const doc = parser.parseFromString(html, 'text/html');
        if (doc.title) {
            document.title = doc.title;
        }
        const oldTarget = resolveRouteTarget(document, targetName);
        const newTarget = resolveRouteTarget(doc, targetName);

        if (oldTarget && newTarget) {
            morph(oldTarget, newTarget);
        }

        if (push) {
            history.pushState({ scrollX: 0, scrollY: 0, targetName: targetName || '' }, '', finalUrl);
            window.scrollTo(0, 0);
        } else if (restoreState && typeof restoreState.scrollY === 'number') {
            window.scrollTo(restoreState.scrollX || 0, restoreState.scrollY || 0);
        }

        scanAndInit();
    }

    function fetchWithRetry(url, signal, retriesLeft) {
        return fetch(url, {
            headers: { 'X-Requested-With': 'Glide-SPA' },
            signal: signal
        }).catch(function(err) {
            if (err && err.name === 'AbortError') throw err;
            if (retriesLeft > 0) {
                return new Promise(function(resolve) {
                    setTimeout(resolve, 250);
                }).then(function() {
                    return fetchWithRetry(url, signal, retriesLeft - 1);
                });
            }
            throw err;
        });
    }

    function navigate(url, push, restoreState, targetName) {
        if (push === undefined) push = true;
        targetName = targetName || '';

        let targetUrl;
        try {
            targetUrl = new URL(url, window.location.href);
            if (targetUrl.origin !== window.location.origin) {
                console.warn('[Glide Router] Cross-origin navigation delegated to browser:', url);
                window.location.href = url;
                return;
            }
        } catch(e) {
            window.location.href = url;
            return;
        }

        const fullTargetUrl = fullURLPath(targetUrl);

        if (push) {
            const currentFull = window.location.pathname + window.location.search + window.location.hash;
            history.replaceState({ scrollX: window.scrollX, scrollY: window.scrollY, targetName: targetName }, '', currentFull);
        }

        if (activeNavController) {
            activeNavController.abort();
        }
        const navId = ++activeNavId;
        const controller = typeof AbortController !== 'undefined' ? new AbortController() : null;
        activeNavController = controller;

        let timedOut = false;
        const timeoutMs = getNavTimeoutMs();
        const timeoutTimer = controller ? setTimeout(function() {
            timedOut = true;
            controller.abort();
        }, timeoutMs) : null;

        const targetEl = resolveRouteTarget(document, targetName);
        let busyActive = false;
        const busyTimer = setTimeout(function() {
            if (navId !== activeNavId) return;
            busyActive = true;
            if (targetEl) targetEl.setAttribute('aria-busy', 'true');
            showProgressBar();
        }, 150);

        document.dispatchEvent(new CustomEvent('glide:navigate-start', {
            bubbles: true,
            detail: { url: fullTargetUrl, target: targetName }
        }));

        // Show cached page immediately on popstate, then revalidate from server
        if (!push && pageCache.has(fullTargetUrl)) {
            const cached = pageCache.get(fullTargetUrl);
            applyHTMLSwap(cached.html, targetName, fullTargetUrl, false, restoreState);
        }

        function cleanup() {
            clearTimeout(busyTimer);
            if (timeoutTimer) clearTimeout(timeoutTimer);
            if (busyActive) {
                if (targetEl) targetEl.removeAttribute('aria-busy');
                hideProgressBar();
            }
            if (activeNavController === controller) {
                activeNavController = null;
            }
        }

        const prefetched = prefetchCache.get(fullTargetUrl);
        const inFlight = !prefetched ? inFlightPrefetches.get(fullTargetUrl) : null;
        const fetchPromise = prefetched
            ? Promise.resolve(makePrefetchResponse(prefetched, targetUrl.href))
            : (inFlight
                ? inFlight.then(function(entry) {
                    if (entry) return makePrefetchResponse(entry, targetUrl.href);
                    return fetchWithRetry(fullTargetUrl, controller ? controller.signal : undefined, 1);
                })
                : fetchWithRetry(fullTargetUrl, controller ? controller.signal : undefined, 1));

        fetchPromise
            .then(function(res) {
                if (navId !== activeNavId) return null;

                let finalPath = fullTargetUrl;
                if (res.redirected && res.url) {
                    const redirUrl = new URL(res.url, window.location.href);
                    if (redirUrl.origin !== window.location.origin) {
                        window.location.href = res.url;
                        return null;
                    }
                    finalPath = fullURLPath(redirUrl);
                }

                if (!res.ok) {
                    console.error('[Glide Router] Navigation failed with HTTP ' + res.status + ': ' + url);
                    renderNavigationError(resolveRouteTarget(document, targetName), res.status, finalPath, targetName, push);
                    document.dispatchEvent(new CustomEvent('glide:navigate-error', {
                        bubbles: true,
                        detail: { url: finalPath, status: res.status }
                    }));
                    return null;
                }

                const okCT = res.headers ? (res.headers.get('Content-Type') || '') : '';
                if (okCT && okCT.indexOf('text/html') === -1 && okCT.indexOf('application/xhtml+xml') === -1) {
                    window.location.href = res.url || finalPath;
                    return null;
                }

                const cc = res.headers ? (res.headers.get('Cache-Control') || '').toLowerCase() : '';
                const noStore = cc.indexOf('no-store') !== -1;

                return res.text().then(function(html) {
                    return { html: html, finalPath: finalPath, noStore: noStore };
                });
            })
            .then(function(payload) {
                if (navId !== activeNavId) return;
                cleanup();
                if (!payload || !payload.html) return;
                if (!payload.noStore) {
                    cacheSetBounded(pageCache, payload.finalPath, { html: payload.html }, PAGE_CACHE_MAX);
                }
                applyHTMLSwap(payload.html, targetName, payload.finalPath, push, restoreState);
                document.dispatchEvent(new CustomEvent('glide:navigate-end', {
                    bubbles: true,
                    detail: { url: payload.finalPath, target: targetName }
                }));
            })
            .catch(function(err) {
                if (navId !== activeNavId) return;
                cleanup();
                if (err && err.name === 'AbortError' && !timedOut) return;
                const status = timedOut ? 408 : 0;
                console.error('[Glide Router] Navigation error:', err);
                renderNavigationError(resolveRouteTarget(document, targetName), status, fullTargetUrl, targetName, push);
                document.dispatchEvent(new CustomEvent('glide:navigate-error', {
                    bubbles: true,
                    detail: { url: fullTargetUrl, status: status, error: err }
                }));
            });
    }

    function shouldInterceptLink(link, e) {
        if (!link) return false;
        if (document.body && document.body.getAttribute('gs-route') === 'off') return false;
        if (e && (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)) return false;
        if (link.closest('[gs-ignore]')) return false;
        if (link.hasAttribute('download')) return false;
        const targetAttr = link.getAttribute('target');
        if (targetAttr && targetAttr.toLowerCase() !== '_self') return false;
        const href = link.getAttribute('href');
        if (!href || href.startsWith('#')) return false;
        try {
            const parsed = new URL(href, window.location.href);
            return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && parsed.origin === window.location.origin;
        } catch(_) {
            return false;
        }
    }

    document.addEventListener('click', function(e) {
        const link = e.target.closest('a');
        if (shouldInterceptLink(link, e)) {
            e.preventDefault();
            const targetName = link.getAttribute('gs-route') || '';
            navigate(link.getAttribute('href'), true, null, targetName);
        }
    });

    window.addEventListener('popstate', function(e) {
        const full = window.location.pathname + window.location.search + window.location.hash;
        const targetName = (e.state && e.state.targetName) ? e.state.targetName : '';
        navigate(full, false, e.state || null, targetName);
    });

    function makePrefetchResponse(entry, fallbackHref) {
        return {
            ok: true,
            status: 200,
            redirected: !!entry.redirected,
            url: entry.finalUrl || fallbackHref,
            headers: {
                get: function(name) {
                    const lower = (name || '').toLowerCase();
                    if (lower === 'content-type') return entry.contentType || '';
                    if (lower === 'cache-control') return entry.cacheControl || '';
                    return '';
                }
            },
            text: function() { return Promise.resolve(entry.html); }
        };
    }

    // ── Prefetching (50ms hover / touchstart with in-flight deduplication) ──
    // Note: Speculation Rules are announced via the server's Speculation-Rules HTTP header
    // (/__gostack/speculationrules.json) so default strict CSP never blocks an inline script.
    (function initPrefetch() {
        if (navigator.connection && navigator.connection.saveData) return;

        const unsafeActionSelector = '[gs-ignore], [download], [href*="logout"], [href*="signout"], [href*="unsubscribe"], [href*="verify"], [href*="confirm"], [href*="reset"], [href*="delete"], [href*="activate"]';

        function doPrefetch(link) {
            if (!shouldInterceptLink(link, null)) return;
            if (link.matches && link.matches(unsafeActionSelector)) return;
            const href = link.getAttribute('href');
            try {
                const full = fullURLPath(new URL(href, window.location.href));
                if (prefetchCache.has(full) || pageCache.has(full) || inFlightPrefetches.has(full)) return;
                const p = fetch(full, { headers: { 'X-Requested-With': 'Glide-SPA', 'Purpose': 'prefetch' } })
                    .then(function(r) {
                        if (!r.ok) return null;
                        const ct = r.headers ? (r.headers.get('Content-Type') || '') : '';
                        if (ct && ct.indexOf('text/html') === -1 && ct.indexOf('application/xhtml+xml') === -1) return null;
                        const cc = r.headers ? (r.headers.get('Cache-Control') || '').toLowerCase() : '';
                        if (cc.indexOf('no-store') !== -1) return null;
                        return r.text().then(function(html) {
                            return {
                                html: html,
                                contentType: ct,
                                cacheControl: cc,
                                finalUrl: r.url || full,
                                redirected: !!r.redirected
                            };
                        });
                    })
                    .then(function(entry) {
                        if (entry && entry.html) {
                            cacheSetBounded(prefetchCache, full, entry, PREFETCH_CACHE_MAX);
                            return entry;
                        }
                        return null;
                    })
                    .catch(function() { return null; })
                    .finally(function() {
                        inFlightPrefetches.delete(full);
                    });
                inFlightPrefetches.set(full, p);
            } catch(_) {}
        }

        let hoverTimer = null;
        const isTouch = 'ontouchstart' in window || (navigator.maxTouchPoints || 0) > 0;
        if (!isTouch) {
            document.addEventListener('mouseover', function(e) {
                const link = e.target.closest('a');
                if (!shouldInterceptLink(link, null)) return;
                clearTimeout(hoverTimer);
                hoverTimer = setTimeout(function() { doPrefetch(link); }, 50);
            });
            document.addEventListener('mouseout', function() {
                clearTimeout(hoverTimer);
            });
        } else {
            document.addEventListener('touchstart', function(e) {
                const link = e.target.closest('a');
                if (link) doPrefetch(link);
            }, { passive: true });
        }
    })();

    if (typeof MutationObserver !== 'undefined') {
        const observer = new MutationObserver(function(mutations) {
            let needsScan = false;
            mutations.forEach(function(m) {
                m.addedNodes.forEach(function(node) {
                    if (node.nodeType === 1) {
                        if (node.hasAttribute('gs-data') || node.querySelector('[gs-data]')) {
                            needsScan = true;
                        }
                    }
                });
            });
            if (needsScan) scanAndInit();
        });
        observer.observe(document.documentElement, { childList: true, subtree: true });
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', scanAndInit);
    } else {
        scanAndInit();
    }

    // Invalidate cached pages/prefetches whenever any non-GET form submits.
    document.addEventListener('submit', function(e) {
        const form = e.target;
        if (form && form.tagName === 'FORM') {
            const method = (form.getAttribute('method') || 'GET').toUpperCase();
            if (method !== 'GET' && method !== 'HEAD') {
                invalidateCache();
            }
        }
    });

    // Public API
    global.Glide = {
        version: '1.0.34',
        init:    scanAndInit,
        eval:    evaluate,
        store:   registerStore,
        invalidateCache: invalidateCache,
        directive: function(name, callback) { customDirectives[name] = callback; },
        magic:     function(name, callback) { customMagics[name] = callback; },
        component: function(name, definition) { componentRegistry[name] = definition; },
        clearPersistedState: function() {
            try {
                const toRemove = [];
                for (let i = 0; i < localStorage.length; i++) {
                    const k = localStorage.key(i);
                    if (k && (k.startsWith('gs_') || k.startsWith('gs_persist_'))) {
                        toRemove.push(k);
                    }
                }
                toRemove.forEach(function(k) { localStorage.removeItem(k); });
            } catch(e) {
                console.error('[Glide] Error clearing persisted state:', e);
            }
        }
    };

    // Global Modal & Component Helpers
    global.GoStack = {
        closeModal: function(id) {
            const el = document.getElementById('gs-modal-' + id);
            if (el) {
                if (el.hasAttribute('gs-transition')) {
                    toggleElement(el, false);
                } else {
                    el.classList.add('gs-hidden');
                }
            }
        },
        showModal: function(id) {
            const el = document.getElementById('gs-modal-' + id);
            if (el) {
                if (el.hasAttribute('gs-transition')) {
                    toggleElement(el, true);
                } else {
                    el.classList.remove('gs-hidden');
                }
            }
        },
        toggleAccordion: function(trigger) {
            if (!trigger) return;
            var item = trigger.closest ? trigger.closest('.gostack-components-accordion-item') : trigger.parentElement;
            if (!item) return;
            var parent = item.parentElement;
            if (parent) {
                var items = parent.querySelectorAll('.gostack-components-accordion-item');
                for (var i = 0; i < items.length; i++) {
                    if (items[i] !== item) {
                        items[i].classList.remove('active');
                    }
                }
            }
            item.classList.toggle('active');
        }
    };

})(typeof window !== 'undefined' ? window : this);
`

// GoStackMethodNames dynamically inspects and extracts the method names declared on the global.GoStack object in GlideJS.
// This is the authoritative single source of truth for runtime GoStack JS method bindings (D42).
// Returns an error if the GoStack object block cannot be located or yields no method names — frozen fallbacks are removed
// to ensure test failures surface real issues rather than silently passing on stale data.
func GoStackMethodNames() ([]string, error) {
	idx := strings.Index(GlideJS, "global.GoStack = {")
	if idx == -1 {
		return nil, fmt.Errorf("GoStackMethodNames: could not locate 'global.GoStack = {' in GlideJS — glide.go may be malformed")
	}
	sub := GlideJS[idx:]
	end := strings.Index(sub, "};")
	if end != -1 {
		sub = sub[:end]
	}
	re := regexp.MustCompile(`([a-zA-Z0-9_]+)\s*:\s*function`)
	matches := re.FindAllStringSubmatch(sub, -1)
	var names []string
	for _, m := range matches {
		names = append(names, m[1])
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("GoStackMethodNames: regex matched zero method names inside GoStack object block — GlideJS structure may have changed")
	}
	return names, nil
}
