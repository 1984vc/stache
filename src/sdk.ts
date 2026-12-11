/**
 * The client SDK, served at /sdk/v1.js. Written with single quotes and string
 * concatenation on purpose: this is a raw JS source string, not TS that
 * Wrangler should parse.
 */
export const SDK_SOURCE = String.raw`(function () {
  'use strict';

  function currentStash() {
    var match = window.location.pathname.match(/^\/s\/([^/]+)/);
    return match ? decodeURIComponent(match[1]) : null;
  }

  function endpoint(suffix) {
    var name = currentStash();
    if (!name) throw new Error('Stache: this page is not inside /s/<name>/');
    return '/api/stashes/' + encodeURIComponent(name) + '/state' + (suffix || '');
  }

  function StacheError(status, body, message) {
    this.name = 'StacheError';
    this.status = status;
    this.body = body;
    this.message = message || ('Stache request failed with ' + status);
  }
  StacheError.prototype = Object.create(Error.prototype);

  var bridgeCounter = 0;
  var bridgePending = new Map();
  var bridgeListening = false;
  var stateSubscribers = new Set();

  function ensureBridgeListener() {
    if (bridgeListening) return;
    bridgeListening = true;
    window.addEventListener('message', function (event) {
      if (event.source !== window.parent) return;
      var msg = event.data;
      if (!msg || typeof msg.type !== 'string') return;
      if (msg.type === 'stache:state:update' && msg.doc) {
        stateSubscribers.forEach(function (fn) {
          try { fn(msg.doc); } catch (_) {}
        });
        return;
      }
      if (msg.type !== 'stache:state:result' && msg.type !== 'stache:me:result') return;
      var entry = bridgePending.get(msg.id);
      if (!entry) return;
      bridgePending.delete(msg.id);
      clearTimeout(entry.timer);
      if (msg.ok) entry.resolve(msg.data);
      else entry.reject(new StacheError(msg.status || 500, msg.data, msg.message));
    });
  }

  function bridgeMe() {
    ensureBridgeListener();
    return new Promise(function (resolve, reject) {
      var id = 'm_' + (++bridgeCounter) + '_' + Math.random().toString(36).slice(2, 8);
      var timer = setTimeout(function () {
        bridgePending.delete(id);
        reject(new StacheError(504, null, 'Stache: timed out waiting for viewer identity'));
      }, 5000);
      bridgePending.set(id, { resolve: resolve, reject: reject, timer: timer });
      window.parent.postMessage({ type: 'stache:me', id: id }, '*');
    });
  }

  function bridgeRequest(method, body, options) {
    ensureBridgeListener();
    return new Promise(function (resolve, reject) {
      var id = 's_' + (++bridgeCounter) + '_' + Math.random().toString(36).slice(2, 8);
      var timer = setTimeout(function () {
        bridgePending.delete(id);
        reject(new StacheError(504, null, 'Stache: timed out waiting for the host shell'));
      }, 15000);
      bridgePending.set(id, { resolve: resolve, reject: reject, timer: timer });
      window.parent.postMessage({
        type: 'stache:state',
        id: id,
        method: method,
        body: body,
        ifMatch: options.ifMatch !== undefined ? options.ifMatch : null,
        suffix: options.suffix || '',
      }, '*');
    });
  }

  async function request(method, body, options) {
    options = options || {};
    if (window.parent && window.parent !== window) {
      return bridgeRequest(method, body, options);
    }
    var headers = { 'x-stache-csrf': '1', accept: 'application/json' };
    if (body !== undefined) headers['content-type'] = 'application/json';
    if (options.ifMatch !== undefined && options.ifMatch !== null) {
      headers['if-match'] = '"v' + options.ifMatch + '"';
    }
    var response = await fetch(endpoint(options.suffix), {
      method: method,
      credentials: 'same-origin',
      headers: headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    var text = await response.text();
    var parsed = null;
    if (text) {
      try { parsed = JSON.parse(text); } catch (_) { parsed = null; }
    }
    if (!response.ok) throw new StacheError(response.status, parsed, parsed && parsed.message);
    return parsed;
  }

  var Stache = {
    name: currentStash,
    endpoint: function () { return endpoint(''); },

    me: async function () {
      if (window.parent && window.parent !== window) {
        return bridgeMe();
      }
      var response = await fetch('/api/me', {
        method: 'GET',
        credentials: 'same-origin',
        headers: { accept: 'application/json' },
      });
      if (!response.ok) return null;
      var parsed = await response.json().catch(function () { return null; });
      return (parsed && parsed.viewer) || null;
    },

    get: function () {
      return request('GET');
    },

    put: function (value, options) {
      return request('PUT', value, options);
    },

    patch: function (partial, options) {
      return request('PATCH', partial, options);
    },

    reset: function () {
      return request('DELETE');
    },

    audit: function (limit) {
      return request('GET', undefined, { suffix: '/audit' + (limit ? '?limit=' + limit : '') });
    },

    update: async function (mutator, options) {
      options = options || {};
      var retries = options.retries === undefined ? 3 : options.retries;
      var doc = await request('GET');
      for (var attempt = 0; attempt <= retries; attempt += 1) {
        var next = await mutator(doc.value, doc);
        try {
          return await request('PUT', next, { ifMatch: doc.version });
        } catch (error) {
          if (error.status !== 412 || attempt === retries) throw error;
          doc = { value: error.body.value, version: error.body.version };
        }
      }
      throw new StacheError(412, null, 'Stache: could not resolve a concurrent update');
    },

    subscribe: function (callback, options) {
      options = options || {};
      var interval = options.interval || 5000;
      var usePoll = Boolean(options.poll);
      var stopped = false;
      var version = -1;
      var timer = null;
      var ws = null;
      var reconnectTimer = null;
      var reconnectDelay = 1000;

      function deliver(doc) {
        if (stopped || !doc || typeof doc.version !== 'number') return;
        if (doc.version === version) return;
        version = doc.version;
        callback(doc.value, doc);
      }

      async function tick() {
        if (stopped || document.hidden) return;
        try {
          var doc = await request('GET');
          deliver(doc);
        } catch (_) {
          /* a failed poll is not fatal */
        }
      }

      function schedulePoll() {
        if (stopped) return;
        timer = setTimeout(async function () {
          await tick();
          schedulePoll();
        }, interval);
      }

      var onVisible = function () { if (!document.hidden) tick(); };
      document.addEventListener('visibilitychange', onVisible);

      if (usePoll) {
        tick();
        schedulePoll();
        return function stop() {
          stopped = true;
          if (timer) clearTimeout(timer);
          document.removeEventListener('visibilitychange', onVisible);
        };
      }

      if (window.parent && window.parent !== window) {
        ensureBridgeListener();
        stateSubscribers.add(deliver);
        if (stateSubscribers.size === 1) {
          window.parent.postMessage({ type: 'stache:state:subscribe' }, '*');
        }
        tick();
        return function stop() {
          stopped = true;
          stateSubscribers.delete(deliver);
          if (stateSubscribers.size === 0) {
            window.parent.postMessage({ type: 'stache:state:unsubscribe' }, '*');
          }
          document.removeEventListener('visibilitychange', onVisible);
        };
      }

      function connectWs() {
        if (stopped || ws) return;
        try {
          var proto = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
          var sock = new WebSocket(proto + window.location.host + endpoint('/ws'));
          ws = sock;
          sock.addEventListener('open', function () { reconnectDelay = 1000; });
          sock.addEventListener('message', function (ev) {
            if (typeof ev.data !== 'string') return;
            try {
              var parsed = JSON.parse(ev.data);
              if (parsed && parsed.type === 'state' && parsed.doc) deliver(parsed.doc);
            } catch (_) {}
          });
          sock.addEventListener('close', function () {
            if (ws === sock) ws = null;
            if (stopped) return;
            var delay = reconnectDelay;
            reconnectDelay = Math.min(reconnectDelay * 2, 10000);
            reconnectTimer = setTimeout(function () {
              reconnectTimer = null;
              if (!stopped && !document.hidden) connectWs();
            }, delay);
          });
          sock.addEventListener('error', function () {
            try { sock.close(); } catch (_) {}
          });
        } catch (_) {
          ws = null;
          schedulePoll();
        }
      }

      tick();
      connectWs();

      return function stop() {
        stopped = true;
        if (timer) clearTimeout(timer);
        if (reconnectTimer) clearTimeout(reconnectTimer);
        if (ws) {
          try { ws.close(); } catch (_) {}
          ws = null;
        }
        document.removeEventListener('visibilitychange', onVisible);
      };
    },
  };

  window.Stache = Stache;
})();
`;
