const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function socketHarness() {
    const source = fs.readFileSync(path.join(__dirname, '../frontend/index.js'), 'utf8');
    const start = source.indexOf('const socketManager = {');
    const end = source.indexOf('// --- UI & Rendering ---', start);
    let instances = [], timers = [], loading = [], renders = 0, savedError = '';
    class FakeSocket {
        static OPEN = 1;
        constructor(url) { this.url = url; this.readyState = 0; instances.push(this); }
        close(code) { this.readyState = 3; this.onclose?.({ code }); }
    }
    const context = {
        WebSocket: FakeSocket, console: {log() {}, error() {}},
        window: {location: {protocol: 'http:', host: 'example.test'}},
        API_BASE_URL: '/api', appState: {gameState: {is_processing: false}},
        DOMElements: {loginError: {textContent: ''}}, modifierSavePending: null,
        showLoading: value => loading.push(value), render: () => renders++,
        finishModifierSave: (_ok, message) => { savedError = message; context.modifierSavePending = null; },
        setTimeout: fn => { timers.push(fn); return timers.length; }, clearTimeout() {},
    };
    vm.createContext(context);
    vm.runInContext(source.slice(start, end) + '\nglobalThis.manager = socketManager;', context);
    return {context, instances, timers, loading, get renders() {return renders;}, get savedError() {return savedError;}};
}

test('websocket reconnect reenables ready buttons and catches retry rejection', async () => {
    const h = socketHarness();
    const promise = h.context.manager.connect();
    h.instances[0].readyState = 1;
    h.instances[0].onopen();
    await promise;
    assert.equal(h.renders, 1);
    assert.equal(h.loading.at(-1), false);
    h.instances[0].close(1006);
    assert.equal(h.loading.at(-1), true);
    assert.equal(h.timers.length, 1);
    h.timers[0]();
    h.instances[1].readyState = 1;
    h.instances[1].onopen();
    assert.equal(h.renders, 2);
    assert.equal(h.loading.at(-1), false);
});

test('logout stops socket reconnection', async () => {
    const h = socketHarness();
    const promise = h.context.manager.connect();
    h.instances[0].readyState = 1; h.instances[0].onopen(); await promise;
    h.context.manager.disconnect();
    assert.equal(h.context.manager.stopped, true);
    assert.equal(h.context.manager.socket, null);
    assert.equal(h.timers.length, 0);
});

test('save disconnect produces explicit feedback instead of remaining pending', async () => {
    const h = socketHarness();
    const promise = h.context.manager.connect();
    h.instances[0].readyState = 1; h.instances[0].onopen(); await promise;
    h.context.modifierSavePending = {current_life: {}};
    h.instances[0].onclose({code: 1009});
    assert.match(h.savedError, /资料过大/);
    assert.equal(h.context.modifierSavePending, null);
});
