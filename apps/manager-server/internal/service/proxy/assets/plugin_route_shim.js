(function () {
  'use strict';

  if (typeof window === 'undefined' || !window) {
    return;
  }

  const SHIM_INSTALLED_SYMBOL = Symbol.for('cpamp.pluginRouteShim.installed.v1');
  if (window[SHIM_INSTALLED_SYMBOL]) {
    return;
  }
  try {
    Object.defineProperty(window, SHIM_INSTALLED_SYMBOL, {
      value: true,
      configurable: false,
      enumerable: false,
      writable: false,
    });
  } catch (_err) {
    return;
  }

  const bootTime = Date.now();
  const STARTUP_RETRY_WINDOW_MS = 300;
  const STARTUP_RETRY_MAX_WAIT_MS = 150;
  const STARTUP_RETRY_INTERVAL_MS = 15;
  const MANAGEMENT_PREFIX = '/v0/management/';

  const ALLOWED_METHODS = Object.create(null);
  ALLOWED_METHODS.GET = true;
  ALLOWED_METHODS.HEAD = true;
  ALLOWED_METHODS.POST = true;
  ALLOWED_METHODS.PUT = true;
  ALLOWED_METHODS.PATCH = true;
  ALLOWED_METHODS.DELETE = true;

  const ALLOWED_CALLER_HEADERS = Object.create(null);
  ALLOWED_CALLER_HEADERS.accept = 'Accept';
  ALLOWED_CALLER_HEADERS['content-type'] = 'Content-Type';
  ALLOWED_CALLER_HEADERS['if-match'] = 'If-Match';
  ALLOWED_CALLER_HEADERS['if-none-match'] = 'If-None-Match';

  const hasOwn = Object.prototype.hasOwnProperty;
  const objectToString = Object.prototype.toString;

  function createAbortError(message) {
    const msg = message || 'The operation was aborted.';
    if (typeof DOMException === 'function') {
      try {
        return new DOMException(msg, 'AbortError');
      } catch (_err) {
        // Fallback below when DOMException is not constructible.
      }
    }
    const err = new Error(msg);
    err.name = 'AbortError';
    return err;
  }

  function getAbortReason(signal) {
    if (signal && signal.reason !== undefined) {
      return signal.reason;
    }
    return createAbortError();
  }

  function createInvalidStateError(message) {
    const msg = message || 'Failed to execute send on XMLHttpRequest: invalid state';
    if (typeof DOMException === 'function') {
      try {
        return new DOMException(msg, 'InvalidStateError');
      } catch (_err) {
        // Fallback below when DOMException is not constructible.
      }
    }
    const err = new Error(msg);
    err.name = 'InvalidStateError';
    return err;
  }

  function resolveHostFacade() {
    let parentWin;
    try {
      parentWin = window.parent;
      if (!parentWin || parentWin === window) {
        return null;
      }
      const host = parentWin.__CPAMP_PLUGIN_HOST__;
      if (
        !host ||
        typeof host !== 'object' ||
        host.version !== 1 ||
        typeof host.getBridgeContext !== 'function' ||
        typeof host.request !== 'function'
      ) {
        return null;
      }
      return host;
    } catch (_err) {
      return null;
    }
  }

  function getBridgeSafe(host) {
    try {
      const ctx = host.getBridgeContext(window);
      return ctx && typeof ctx === 'object' ? ctx : null;
    } catch (_err) {
      return null;
    }
  }

  function notifyShimNotice(host, kind) {
    if (!host || typeof host.reportShimNotice !== 'function') {
      return;
    }
    try {
      host.reportShimNotice(window, kind);
    } catch (_err) {
      // Ignore notice callback failures so plugin requests are never disrupted.
    }
  }

  function isL1BridgeReady(bridge) {
    return (
      bridge !== null &&
      typeof bridge === 'object' &&
      bridge.mode === 'full-web' &&
      bridge.pluginRouteBase !== null &&
      typeof bridge.pluginRouteBase === 'string' &&
      bridge.pluginRouteBase.length > 0 &&
      Array.isArray(bridge.managementRoutes)
    );
  }

  function normalizeMethod(rawMethod) {
    if (rawMethod === undefined || rawMethod === null) {
      return 'GET';
    }
    if (typeof rawMethod !== 'string') {
      return '';
    }
    const upper = rawMethod.trim().toUpperCase();
    return ALLOWED_METHODS[upper] === true ? upper : '';
  }

  function isUnprefixedManagementPath(pathname) {
    return (
      pathname === '/v0/management' ||
      pathname.startsWith('/v0/management/') ||
      pathname === '/v8/management' ||
      pathname.startsWith('/v8/management/')
    );
  }

  function parseSameOriginUrl(rawUrl) {
    if (rawUrl === undefined || rawUrl === null) {
      return null;
    }
    let parsed;
    try {
      const baseUrl =
        typeof document !== 'undefined' &&
        document &&
        typeof document.baseURI === 'string' &&
        document.baseURI.length > 0
          ? document.baseURI
          : window.location.href;
      parsed = new URL(String(rawUrl), baseUrl);
    } catch (_err) {
      return null;
    }
    if (parsed.origin !== window.location.origin) {
      return null;
    }
    if (parsed.username || parsed.password) {
      return null;
    }
    return parsed;
  }

  function parseSameOriginManagementUrl(rawUrl) {
    const parsed = parseSameOriginUrl(rawUrl);
    if (!parsed || !isUnprefixedManagementPath(parsed.pathname)) {
      return null;
    }
    return parsed;
  }

  function parseCandidateUrl(rawUrl) {
    const parsed = parseSameOriginUrl(rawUrl);
    if (!parsed || !parsed.pathname.startsWith(MANAGEMENT_PREFIX)) {
      return null;
    }
    return parsed;
  }

  function isDeclaredRoute(bridge, method, pathname) {
    if (!isL1BridgeReady(bridge)) {
      return false;
    }
    const routes = bridge.managementRoutes;
    for (let i = 0; i < routes.length; i += 1) {
      const route = routes[i];
      if (route && route.method === method && route.path === pathname) {
        return true;
      }
    }
    return false;
  }

  function shouldRetryStartupBridge(host, bridge) {
    if (!host || bridge !== null) {
      return false;
    }
    if (typeof document === 'undefined' || !document) {
      return false;
    }
    return (
      document.readyState === 'loading' &&
      Date.now() - bootTime < STARTUP_RETRY_WINDOW_MS
    );
  }

  function resolveHostAndBridge(signal) {
    const host = resolveHostFacade();
    if (!host) {
      return Promise.resolve({ host: null, bridge: null });
    }
    const immediateBridge = getBridgeSafe(host);
    if (immediateBridge !== null || !shouldRetryStartupBridge(host, immediateBridge)) {
      return Promise.resolve({ host: host, bridge: immediateBridge });
    }
    if (signal && signal.aborted) {
      return Promise.reject(getAbortReason(signal));
    }

    return new Promise(function (resolve, reject) {
      const deadline = Date.now() + STARTUP_RETRY_MAX_WAIT_MS;
      let timerId = null;
      let settled = false;

      function cleanup() {
        if (timerId !== null) {
          clearTimeout(timerId);
          timerId = null;
        }
        if (signal && typeof signal.removeEventListener === 'function') {
          try {
            signal.removeEventListener('abort', onAbort);
          } catch (_err) {
            // Ignore teardown errors on custom signals.
          }
        }
      }

      function onAbort() {
        if (settled) {
          return;
        }
        settled = true;
        cleanup();
        reject(getAbortReason(signal));
      }

      if (signal && typeof signal.addEventListener === 'function') {
        try {
          signal.addEventListener('abort', onAbort, { once: true });
        } catch (_err) {
          // Ignore listener failures on custom signals.
        }
      }

      function poll() {
        if (settled) {
          return;
        }
        if (signal && signal.aborted) {
          onAbort();
          return;
        }
        const currentHost = resolveHostFacade();
        const currentBridge = currentHost ? getBridgeSafe(currentHost) : null;
        if (currentBridge !== null || Date.now() >= deadline) {
          settled = true;
          cleanup();
          resolve({ host: currentHost, bridge: currentBridge });
          return;
        }
        const remaining = deadline - Date.now();
        const delay = remaining < STARTUP_RETRY_INTERVAL_MS ? remaining : STARTUP_RETRY_INTERVAL_MS;
        timerId = setTimeout(poll, delay > 0 ? delay : 1);
      }

      timerId = setTimeout(poll, STARTUP_RETRY_INTERVAL_MS);
    });
  }

  function isStrippedHeader(lowerName) {
    return (
      lowerName === 'authorization' ||
      lowerName === 'cookie' ||
      lowerName.startsWith('x-cpa-plugin-') ||
      lowerName.startsWith('x-cpamp-')
    );
  }

  function normalizeHeaders(rawHeaders) {
    const filtered = {};
    if (rawHeaders === undefined || rawHeaders === null) {
      return filtered;
    }

    function applyEntry(rawName, rawValue) {
      if (rawName === undefined || rawName === null) {
        return;
      }
      const lower = String(rawName).trim().toLowerCase();
      if (!lower || isStrippedHeader(lower)) {
        return;
      }
      const canonical = ALLOWED_CALLER_HEADERS[lower];
      if (!canonical) {
        return;
      }
      if (rawValue === undefined || rawValue === null) {
        return;
      }
      const valueStr = String(rawValue).trim();
      if (valueStr.length === 0) {
        return;
      }
      if (hasOwn.call(filtered, canonical)) {
        filtered[canonical] = filtered[canonical] + ', ' + valueStr;
      } else {
        filtered[canonical] = valueStr;
      }
    }

    if (
      (typeof Headers === 'function' && rawHeaders instanceof Headers) ||
      (typeof rawHeaders === 'object' &&
        typeof rawHeaders.forEach === 'function' &&
        typeof rawHeaders.get === 'function' &&
        typeof rawHeaders.append === 'function')
    ) {
      rawHeaders.forEach(function (value, key) {
        applyEntry(key, value);
      });
      return filtered;
    }

    if (Array.isArray(rawHeaders)) {
      for (let i = 0; i < rawHeaders.length; i += 1) {
        const pair = rawHeaders[i];
        if (pair && pair.length >= 2) {
          applyEntry(pair[0], pair[1]);
        }
      }
      return filtered;
    }

    if (
      typeof rawHeaders === 'object' &&
      typeof Symbol === 'function' &&
      typeof rawHeaders[Symbol.iterator] === 'function'
    ) {
      for (const pair of rawHeaders) {
        if (pair && pair.length >= 2) {
          applyEntry(pair[0], pair[1]);
        }
      }
      return filtered;
    }

    if (typeof rawHeaders === 'object') {
      const keys = Object.keys(rawHeaders);
      for (let i = 0; i < keys.length; i += 1) {
        const key = keys[i];
        applyEntry(key, rawHeaders[key]);
      }
    }

    return filtered;
  }

  function isUrlSearchParams(value) {
    if (typeof URLSearchParams === 'function' && value instanceof URLSearchParams) {
      return true;
    }
    return objectToString.call(value) === '[object URLSearchParams]';
  }

  function isArrayBufferValue(value) {
    if (typeof ArrayBuffer === 'function' && value instanceof ArrayBuffer) {
      return true;
    }
    return objectToString.call(value) === '[object ArrayBuffer]';
  }

  function isFormDataOrBlobOrStream(value) {
    if (!value || typeof value !== 'object') {
      return false;
    }
    if (typeof FormData === 'function' && value instanceof FormData) {
      return true;
    }
    if (typeof Blob === 'function' && value instanceof Blob) {
      return true;
    }
    if (typeof ReadableStream === 'function' && value instanceof ReadableStream) {
      return true;
    }
    const tag = objectToString.call(value);
    return (
      tag === '[object FormData]' ||
      tag === '[object Blob]' ||
      tag === '[object File]' ||
      tag === '[object ReadableStream]'
    );
  }

  function extractExplicitBody(rawBody, filteredHeaders) {
    if (rawBody === undefined || rawBody === null) {
      return { supported: true, hasBody: false, body: undefined };
    }
    if (typeof rawBody === 'string') {
      return { supported: true, hasBody: true, body: rawBody };
    }
    if (isFormDataOrBlobOrStream(rawBody)) {
      return { supported: false, hasBody: false, body: undefined };
    }
    if (isUrlSearchParams(rawBody)) {
      if (!hasOwn.call(filteredHeaders, 'Content-Type')) {
        filteredHeaders['Content-Type'] = 'application/x-www-form-urlencoded;charset=UTF-8';
      }
      return { supported: true, hasBody: true, body: rawBody.toString() };
    }
    if (isArrayBufferValue(rawBody) || ArrayBuffer.isView(rawBody)) {
      if (typeof TextDecoder !== 'function') {
        return { supported: false, hasBody: false, body: undefined };
      }
      try {
        const bytes = ArrayBuffer.isView(rawBody)
          ? new Uint8Array(rawBody.buffer, rawBody.byteOffset, rawBody.byteLength)
          : new Uint8Array(rawBody);
        const decoded = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
        return { supported: true, hasBody: true, body: decoded };
      } catch (_err) {
        return { supported: false, hasBody: false, body: undefined };
      }
    }
    return { supported: false, hasBody: false, body: undefined };
  }

  function isTextualContentType(rawContentType) {
    if (!rawContentType || typeof rawContentType !== 'string') {
      return true;
    }
    const mediaType = rawContentType.split(';')[0].trim().toLowerCase();
    if (!mediaType) {
      return true;
    }
    return (
      mediaType.startsWith('text/') ||
      mediaType === 'application/json' ||
      mediaType.endsWith('+json') ||
      mediaType === 'application/x-www-form-urlencoded'
    );
  }

  function isRequestInput(input) {
    if (typeof Request === 'function' && input instanceof Request) {
      return true;
    }
    return (
      Boolean(input) &&
      typeof input === 'object' &&
      typeof input.url === 'string' &&
      typeof input.method === 'string' &&
      typeof input.clone === 'function'
    );
  }

  function isNullBodyStatus(status) {
    return status === 204 || status === 205 || status === 304;
  }

  function raceWithAbortSignal(promise, signal) {
    if (!signal) {
      return promise;
    }
    if (signal.aborted) {
      return Promise.reject(getAbortReason(signal));
    }
    return new Promise(function (resolve, reject) {
      let settled = false;

      function cleanup() {
        if (typeof signal.removeEventListener === 'function') {
          try {
            signal.removeEventListener('abort', onAbort);
          } catch (_err) {
            // Ignore teardown errors on custom signals.
          }
        }
      }

      function onAbort() {
        if (settled) {
          return;
        }
        settled = true;
        cleanup();
        reject(getAbortReason(signal));
      }

      if (typeof signal.addEventListener === 'function') {
        try {
          signal.addEventListener('abort', onAbort, { once: true });
        } catch (_err) {
          // Ignore listener failures on custom signals.
        }
      }

      if (signal.aborted) {
        onAbort();
        return;
      }

      Promise.resolve(promise)
        .then(
          function (value) {
            if (settled) {
              return;
            }
            settled = true;
            resolve(value);
          },
          function (err) {
            if (settled) {
              return;
            }
            settled = true;
            reject(err);
          }
        )
        .finally(cleanup);
    });
  }

  function toChildRealmFetchError(err) {
    if (err instanceof Error) {
      return err;
    }
    const code = err && typeof err.code === 'string' && err.code ? err.code : '';
    const message =
      err && typeof err.message === 'string' && err.message
        ? err.message
        : 'Host bridge request failed';
    const wrapped =
      code === 'request_failed' || code === 'redirect_blocked'
        ? new TypeError(message)
        : new Error(message);
    if (code) {
      wrapped.code = code;
    }
    return wrapped;
  }

  async function executeL1BridgeRequest(host, initialBridge, params) {
    const reqPayload = {
      target: 'route',
      method: params.method,
      path: params.pathname,
      query: params.search,
      headers: params.headers,
    };
    if (params.hasBody) {
      reqPayload.body = params.body;
    }
    if (params.signal) {
      reqPayload.signal = params.signal;
    }
    if (typeof params.timeoutMs === 'number' && Number.isFinite(params.timeoutMs) && params.timeoutMs > 0) {
      reqPayload.timeoutMs = params.timeoutMs;
    }

    let firstRes;
    try {
      firstRes = await host.request(window, reqPayload);
    } catch (err) {
      if (
        (params.method === 'GET' || params.method === 'HEAD') &&
        err &&
        err.code === 'runtime_changed' &&
        !(params.signal && params.signal.aborted)
      ) {
        const nextBridge = getBridgeSafe(host);
        if (
          nextBridge &&
          (nextBridge.runtimeGeneration !== initialBridge.runtimeGeneration ||
            nextBridge.artifactSha256 !== initialBridge.artifactSha256) &&
          isDeclaredRoute(nextBridge, params.method, params.pathname)
        ) {
          return await host.request(window, reqPayload);
        }
      }
      throw err;
    }

    if (
      (params.method === 'GET' || params.method === 'HEAD') &&
      firstRes &&
      firstRes.status === 409 &&
      firstRes.errorCode === 'plugin_generation_mismatch' &&
      typeof host.refreshBridge === 'function'
    ) {
      const refreshOptions =
        typeof initialBridge.runtimeGeneration === 'number'
          ? { observedGeneration: initialBridge.runtimeGeneration }
          : undefined;
      let refreshed;
      try {
        refreshed = await raceWithAbortSignal(
          host.refreshBridge(window, refreshOptions),
          params.signal
        );
      } catch (_err) {
        if (params.signal && params.signal.aborted) {
          throw getAbortReason(params.signal);
        }
        return firstRes;
      }
      if (params.signal && params.signal.aborted) {
        throw getAbortReason(params.signal);
      }
      if (refreshed && refreshed.status === 'updated') {
        const nextBridge = getBridgeSafe(host);
        if (isDeclaredRoute(nextBridge, params.method, params.pathname)) {
          return await host.request(window, reqPayload);
        }
      }
    }

    return firstRes;
  }

  // --- fetch wrapper ---
  if (typeof window.fetch === 'function') {
    const nativeFetch = window.fetch;

    window.fetch = async function cpampPluginRouteFetch(input, init) {
      const originalArgs = arguments;
      const passThrough = function () {
        return nativeFetch.apply(window, originalArgs);
      };

      const isReq = isRequestInput(input);
      let rawUrl;
      if (isReq) {
        rawUrl = input.url;
      } else if (input && typeof input === 'object' && typeof input.href === 'string') {
        rawUrl = input.href;
      } else {
        rawUrl = String(input);
      }

      const parsedUrl = parseCandidateUrl(rawUrl);
      if (!parsedUrl) {
        const mgmtUrl = parseSameOriginManagementUrl(rawUrl);
        if (!mgmtUrl) {
          return passThrough();
        }
        const host = resolveHostFacade();
        const bridge = host ? getBridgeSafe(host) : null;
        const nativeResp = await passThrough();
        if (
          nativeResp &&
          nativeResp.status === 404 &&
          host &&
          bridge &&
          bridge.mode === 'full-web'
        ) {
          notifyShimNotice(host, 'undeclared_management_route');
        }
        return nativeResp;
      }

      const rawMethod =
        init && init.method !== undefined
          ? init.method
          : isReq
            ? input.method
            : 'GET';
      const method = normalizeMethod(rawMethod);
      if (!method) {
        return passThrough();
      }

      const hasInitBody = Boolean(init && hasOwn.call(init, 'body') && init.body !== undefined);
      if ((method === 'GET' || method === 'HEAD') && hasInitBody && init.body !== null) {
        return passThrough();
      }

      let signal;
      if (init && init.signal !== undefined) {
        signal = init.signal || undefined;
      } else if (isReq && input.signal) {
        signal = input.signal;
      }

      const resolved = await resolveHostAndBridge(signal);
      if (!resolved.host || !isDeclaredRoute(resolved.bridge, method, parsedUrl.pathname)) {
        if (parseSameOriginManagementUrl(rawUrl)) {
          const nativeResp = await passThrough();
          if (
            nativeResp &&
            nativeResp.status === 404 &&
            resolved.host &&
            resolved.bridge &&
            resolved.bridge.mode === 'full-web'
          ) {
            notifyShimNotice(resolved.host, 'undeclared_management_route');
          }
          return nativeResp;
        }
        return passThrough();
      }

      const rawHeaders =
        init && init.headers !== undefined
          ? init.headers
          : isReq
            ? input.headers
            : undefined;
      const filteredHeaders = normalizeHeaders(rawHeaders);

      let hasBody = false;
      let bodyText;

      if (method !== 'GET' && method !== 'HEAD') {
        if (hasInitBody) {
          const extracted = extractExplicitBody(init.body, filteredHeaders);
          if (!extracted.supported) {
            return passThrough();
          }
          hasBody = extracted.hasBody;
          bodyText = extracted.body;
        } else if (isReq) {
          if (input.bodyUsed) {
            return passThrough();
          }
          if (input.body !== null) {
            if (input.body && input.body.locked) {
              return passThrough();
            }
            let inputContentType = null;
            if (input.headers && typeof input.headers.get === 'function') {
              inputContentType = input.headers.get('content-type');
            }
            if (!isTextualContentType(inputContentType)) {
              return passThrough();
            }
            if (
              hasOwn.call(filteredHeaders, 'Content-Type') &&
              !isTextualContentType(filteredHeaders['Content-Type'])
            ) {
              return passThrough();
            }
            if (typeof TextDecoder !== 'function') {
              return passThrough();
            }
            try {
              const cloned = input.clone();
              const arrBuf = await cloned.arrayBuffer();
              const readText = new TextDecoder('utf-8', { fatal: true }).decode(
                new Uint8Array(arrBuf)
              );
              if (readText.length > 0 || input.body !== undefined) {
                hasBody = true;
                bodyText = readText;
              }
            } catch (_err) {
              return passThrough();
            }
            if (
              !hasOwn.call(filteredHeaders, 'Content-Type') &&
              typeof inputContentType === 'string' &&
              inputContentType.length > 0 &&
              !(init && init.headers !== undefined)
            ) {
              filteredHeaders['Content-Type'] = inputContentType;
            }
          }
        }
      }

      if (isReq && input.body && typeof input.body.cancel === 'function' && !input.body.locked) {
        try {
          const cancelResult = input.body.cancel();
          if (cancelResult && typeof cancelResult.catch === 'function') {
            cancelResult.catch(function () {});
          }
        } catch (_err) {
          // Ignore best-effort body cancellation errors.
        }
      }

      let res;
      try {
        res = await executeL1BridgeRequest(resolved.host, resolved.bridge, {
          method: method,
          pathname: parsedUrl.pathname,
          search: parsedUrl.search,
          headers: filteredHeaders,
          hasBody: hasBody,
          body: bodyText,
          signal: signal,
        });
      } catch (err) {
        if (
          signal &&
          signal.aborted &&
          (err === signal.reason ||
            (err && (err.code === 'request_aborted' || err.name === 'AbortError')))
        ) {
          throw getAbortReason(signal);
        }
        if (
          err &&
          (err.code === 'unsupported_response_content_type' ||
            err.code === 'invalid_response_encoding')
        ) {
          notifyShimNotice(resolved.host, 'unsupported_response');
        }
        throw toChildRealmFetchError(err);
      }
      const responseBody =
        method === 'HEAD' || isNullBodyStatus(res.status) ? null : res.body;
      const resp = new Response(responseBody, {
        status: res.status,
        statusText: typeof res.statusText === 'string' ? res.statusText : '',
        headers: res.headers || {},
      });
      try {
        Object.defineProperty(resp, 'url', {
          value: parsedUrl.href,
          configurable: true,
          enumerable: true,
        });
      } catch (_err) {
        // Ignore non-configurable Response.url descriptors in strict environments.
      }
      return resp;
    };
  }

  // --- XMLHttpRequest wrapper ---
  if (typeof window.XMLHttpRequest === 'function' && window.XMLHttpRequest.prototype) {
    const xhrProto = window.XMLHttpRequest.prototype;
    const nativeOpen = xhrProto.open;
    const nativeSetRequestHeader = xhrProto.setRequestHeader;
    const nativeSend = xhrProto.send;
    const nativeAbort = xhrProto.abort;
    const nativeGetResponseHeader = xhrProto.getResponseHeader;
    const nativeGetAllResponseHeaders = xhrProto.getAllResponseHeaders;

    const xhrStateMap = new WeakMap();

    const OVERRIDDEN_PROPS = [
      'readyState',
      'status',
      'statusText',
      'responseText',
      'response',
      'responseURL',
    ];

    function clearInstanceOverrides(xhr) {
      for (let i = 0; i < OVERRIDDEN_PROPS.length; i += 1) {
        const prop = OVERRIDDEN_PROPS[i];
        if (hasOwn.call(xhr, prop)) {
          try {
            delete xhr[prop];
          } catch (_err) {
            // Ignore non-configurable properties.
          }
        }
      }
    }

    function applyInstanceOverrides(xhr, state) {
      Object.defineProperties(xhr, {
        readyState: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.readyState;
          },
        },
        status: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.status;
          },
        },
        statusText: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.statusText;
          },
        },
        responseText: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.responseText;
          },
        },
        response: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.response;
          },
        },
        responseURL: {
          configurable: true,
          enumerable: true,
          get: function () {
            return state.responseURL;
          },
        },
      });
    }

    function dispatchXhrEvent(xhr, type) {
      let eventObj;
      if (typeof Event === 'function') {
        try {
          eventObj = new Event(type);
        } catch (_err) {
          eventObj = { type: type, target: xhr, currentTarget: xhr };
        }
      } else {
        eventObj = { type: type, target: xhr, currentTarget: xhr };
      }

      if (typeof xhr.dispatchEvent === 'function' && eventObj instanceof Event) {
        try {
          xhr.dispatchEvent(eventObj);
          return;
        } catch (_err) {
          // Fall through to handler property invocation if dispatchEvent fails.
        }
      }

      const handler = xhr['on' + type];
      if (typeof handler === 'function') {
        try {
          handler.call(xhr, eventObj);
        } catch (_err) {
          // Preserve standard event isolation.
        }
      }
    }

    function computeXhrResponse(responseType, bodyText) {
      if (responseType === 'json') {
        if (typeof bodyText !== 'string' || bodyText.length === 0) {
          return null;
        }
        try {
          return JSON.parse(bodyText);
        } catch (_err) {
          return null;
        }
      }
      return bodyText;
    }

    function isSupportedXhrResponseType(responseType) {
      return responseType === '' || responseType === 'text' || responseType === 'json';
    }

    function cleanupXhrRuntime(state) {
      if (state.timeoutId !== null) {
        clearTimeout(state.timeoutId);
        state.timeoutId = null;
      }
      state.controller = null;
    }

    function isCurrentXhrState(xhr, state) {
      return xhrStateMap.get(xhr) === state && !state.aborted && !state.timedOut;
    }

    xhrProto.open = function cpampPluginRouteXhrOpen(method, url, asyncFlag) {
      const prev = xhrStateMap.get(this);
      if (prev) {
        prev.aborted = true;
        prev.inFlight = false;
        prev.pendingResolve = false;
        if (prev.controller) {
          try {
            prev.controller.abort();
          } catch (_err) {
            // Ignore abort teardown errors.
          }
        }
        cleanupXhrRuntime(prev);
        xhrStateMap.delete(this);
      }
      clearInstanceOverrides(this);

      const isAsync = arguments.length < 3 ? true : Boolean(asyncFlag);
      const openResult = nativeOpen.apply(this, arguments);

      const state = {
        method: typeof method === 'string' ? method : '',
        url: url !== undefined && url !== null ? String(url) : '',
        async: isAsync,
        headers: [],
        intercepted: false,
        inFlight: false,
        pendingResolve: false,
        aborted: false,
        timedOut: false,
        controller: null,
        timeoutId: null,
        readyState: 1,
        status: 0,
        statusText: '',
        responseText: '',
        response: '',
        responseURL: '',
        responseHeaders: {},
      };
      xhrStateMap.set(this, state);
      return openResult;
    };

    xhrProto.setRequestHeader = function cpampPluginRouteXhrSetRequestHeader(name, value) {
      const res = nativeSetRequestHeader.apply(this, arguments);
      const state = xhrStateMap.get(this);
      if (state && state.readyState === 1 && !state.inFlight && !state.pendingResolve) {
        state.headers.push([String(name), String(value)]);
      }
      return res;
    };

    xhrProto.abort = function cpampPluginRouteXhrAbort() {
      const state = xhrStateMap.get(this);
      if (!state || (!state.intercepted && !state.pendingResolve)) {
        return nativeAbort.apply(this, arguments);
      }
      if (!state.inFlight && !state.pendingResolve) {
        state.aborted = true;
        state.readyState = 0;
        state.status = 0;
        state.statusText = '';
        state.responseText = '';
        state.response = this.responseType === 'json' ? null : '';
        state.responseURL = '';
        try {
          nativeAbort.apply(this, arguments);
        } catch (_err) {
          // Ignore native abort errors.
        }
        return;
      }
      state.aborted = true;
      state.inFlight = false;
      state.pendingResolve = false;
      if (state.controller) {
        try {
          state.controller.abort();
        } catch (_err) {
          // Ignore abort teardown errors.
        }
      }
      cleanupXhrRuntime(state);
      try {
        nativeAbort.apply(this, arguments);
      } catch (_err) {
        // Ignore native abort errors.
      }
      if (xhrStateMap.get(this) !== state) {
        return;
      }
      if (!state.intercepted) {
        state.intercepted = true;
        applyInstanceOverrides(this, state);
      }
      state.readyState = 4;
      state.status = 0;
      state.statusText = '';
      state.responseText = '';
      state.response = this.responseType === 'json' ? null : '';
      state.responseURL = '';
      dispatchXhrEvent(this, 'readystatechange');
      if (xhrStateMap.get(this) !== state) {
        return;
      }
      dispatchXhrEvent(this, 'abort');
      if (xhrStateMap.get(this) !== state) {
        return;
      }
      dispatchXhrEvent(this, 'loadend');
      if (xhrStateMap.get(this) !== state) {
        return;
      }
      state.readyState = 0;
    };

    xhrProto.getResponseHeader = function cpampPluginRouteXhrGetResponseHeader(name) {
      const state = xhrStateMap.get(this);
      if (!state || !state.intercepted) {
        return nativeGetResponseHeader.apply(this, arguments);
      }
      if (state.readyState < 2 || !name) {
        return null;
      }
      const target = String(name).toLowerCase();
      const keys = Object.keys(state.responseHeaders);
      for (let i = 0; i < keys.length; i += 1) {
        if (keys[i].toLowerCase() === target) {
          return state.responseHeaders[keys[i]];
        }
      }
      return null;
    };

    xhrProto.getAllResponseHeaders = function cpampPluginRouteXhrGetAllResponseHeaders() {
      const state = xhrStateMap.get(this);
      if (!state || !state.intercepted) {
        return nativeGetAllResponseHeaders.apply(this, arguments);
      }
      if (state.readyState < 2) {
        return '';
      }
      const keys = Object.keys(state.responseHeaders);
      if (keys.length === 0) {
        return '';
      }
      const lines = [];
      for (let i = 0; i < keys.length; i += 1) {
        lines.push(keys[i].toLowerCase() + ': ' + state.responseHeaders[keys[i]]);
      }
      return lines.join('\r\n') + '\r\n';
    };

    function attachNativeManagementLoadNotice(xhr, state, host, bridge) {
      if (!host || !bridge || bridge.mode !== 'full-web') {
        return;
      }
      if (typeof xhr.addEventListener !== 'function') {
        return;
      }
      try {
        xhr.addEventListener(
          'load',
          function onNativeManagementLoad() {
            if (xhrStateMap.get(xhr) === state && !state.aborted && xhr.status === 404) {
              notifyShimNotice(host, 'undeclared_management_route');
            }
          },
          { once: true }
        );
      } catch (_err) {
        // Ignore listener attachment failures on non-standard XHR instances.
      }
    }

    xhrProto.send = function cpampPluginRouteXhrSend(rawBody) {
      const xhr = this;
      const state = xhrStateMap.get(xhr);
      if (!state || !state.async) {
        return nativeSend.apply(xhr, arguments);
      }
      if (state.readyState !== 1 || state.inFlight || state.pendingResolve) {
        if (state.intercepted || state.pendingResolve) {
          throw createInvalidStateError(
            'Failed to execute send on XMLHttpRequest: invalid state'
          );
        }
        return nativeSend.apply(xhr, arguments);
      }

      const parsedUrl = parseCandidateUrl(state.url);
      if (!parsedUrl) {
        if (parseSameOriginManagementUrl(state.url)) {
          const mgmtHost = resolveHostFacade();
          const mgmtBridge = mgmtHost ? getBridgeSafe(mgmtHost) : null;
          attachNativeManagementLoadNotice(xhr, state, mgmtHost, mgmtBridge);
        }
        return nativeSend.apply(xhr, arguments);
      }

      const responseType = typeof xhr.responseType === 'string' ? xhr.responseType : '';
      if (!isSupportedXhrResponseType(responseType)) {
        return nativeSend.apply(xhr, arguments);
      }

      const method = normalizeMethod(state.method);
      if (!method) {
        return nativeSend.apply(xhr, arguments);
      }

      const filteredHeaders = normalizeHeaders(state.headers);
      let hasBody = false;
      let bodyText;
      if (method !== 'GET' && method !== 'HEAD') {
        const extracted = extractExplicitBody(rawBody, filteredHeaders);
        if (!extracted.supported) {
          return nativeSend.apply(xhr, arguments);
        }
        hasBody = extracted.hasBody;
        bodyText = extracted.body;
      }

      const host = resolveHostFacade();
      if (!host) {
        return nativeSend.apply(xhr, arguments);
      }

      const immediateBridge = getBridgeSafe(host);
      const needsStartupWait = shouldRetryStartupBridge(host, immediateBridge);

      if (!needsStartupWait) {
        if (!isDeclaredRoute(immediateBridge, method, parsedUrl.pathname)) {
          if (parseSameOriginManagementUrl(state.url)) {
            attachNativeManagementLoadNotice(xhr, state, host, immediateBridge);
          }
          return nativeSend.apply(xhr, arguments);
        }
        startInterceptedXhr(xhr, state, host, immediateBridge, {
          method: method,
          parsedUrl: parsedUrl,
          filteredHeaders: filteredHeaders,
          hasBody: hasBody,
          bodyText: bodyText,
          responseType: responseType,
        });
        return;
      }

      const sendArgs = Array.prototype.slice.call(arguments);
      const startupController = typeof AbortController === 'function' ? new AbortController() : null;
      state.pendingResolve = true;
      state.controller = startupController;

      resolveHostAndBridge(startupController ? startupController.signal : undefined).then(
        function (resolved) {
          if (!isCurrentXhrState(xhr, state) || !state.pendingResolve) {
            return;
          }
          state.pendingResolve = false;
          state.controller = null;
          if (!resolved.host || !isDeclaredRoute(resolved.bridge, method, parsedUrl.pathname)) {
            if (parseSameOriginManagementUrl(state.url)) {
              attachNativeManagementLoadNotice(xhr, state, resolved.host, resolved.bridge);
            }
            nativeSend.apply(xhr, sendArgs);
            return;
          }
          startInterceptedXhr(xhr, state, resolved.host, resolved.bridge, {
            method: method,
            parsedUrl: parsedUrl,
            filteredHeaders: filteredHeaders,
            hasBody: hasBody,
            bodyText: bodyText,
            responseType: responseType,
          });
        },
        function () {
          state.pendingResolve = false;
          state.controller = null;
        }
      );
    };

    function startInterceptedXhr(xhr, state, host, bridge, reqInfo) {
      state.intercepted = true;
      state.inFlight = true;
      state.aborted = false;
      state.timedOut = false;
      state.readyState = 1;
      state.status = 0;
      state.statusText = '';
      state.responseText = '';
      state.response = reqInfo.responseType === 'json' ? null : '';
      state.responseURL = '';
      state.responseHeaders = {};
      applyInstanceOverrides(xhr, state);

      const controller = typeof AbortController === 'function' ? new AbortController() : null;
      state.controller = controller;

      const timeoutMs =
        typeof xhr.timeout === 'number' && Number.isFinite(xhr.timeout) && xhr.timeout > 0
          ? xhr.timeout
          : 0;
      if (timeoutMs > 0) {
        state.timeoutId = setTimeout(function () {
          if (!state.inFlight || !isCurrentXhrState(xhr, state)) {
            return;
          }
          state.timedOut = true;
          state.inFlight = false;
          if (controller) {
            try {
              controller.abort();
            } catch (_err) {
              // Ignore abort errors during timeout.
            }
          }
          cleanupXhrRuntime(state);
          if (xhrStateMap.get(xhr) !== state || state.aborted) {
            return;
          }
          state.readyState = 4;
          state.status = 0;
          state.statusText = '';
          state.responseText = '';
          state.response = reqInfo.responseType === 'json' ? null : '';
          state.responseURL = '';
          dispatchXhrEvent(xhr, 'readystatechange');
          if (xhrStateMap.get(xhr) !== state || state.aborted) {
            return;
          }
          dispatchXhrEvent(xhr, 'timeout');
          if (xhrStateMap.get(xhr) !== state || state.aborted) {
            return;
          }
          dispatchXhrEvent(xhr, 'loadend');
        }, timeoutMs);
      }

      const forwardedTimeoutMs =
        timeoutMs > 0 ? Math.min(Math.max(Math.round(timeoutMs), 1000), 60000) : undefined;

      executeL1BridgeRequest(host, bridge, {
        method: reqInfo.method,
        pathname: reqInfo.parsedUrl.pathname,
        search: reqInfo.parsedUrl.search,
        headers: reqInfo.filteredHeaders,
        hasBody: reqInfo.hasBody,
        body: reqInfo.bodyText,
        signal: controller ? controller.signal : undefined,
        timeoutMs: forwardedTimeoutMs,
      }).then(
        function (res) {
          if (!state.inFlight || !isCurrentXhrState(xhr, state)) {
            return;
          }
          state.inFlight = false;
          cleanupXhrRuntime(state);

          const bodyStr =
            reqInfo.method === 'HEAD' || isNullBodyStatus(res.status)
              ? ''
              : typeof res.body === 'string'
                ? res.body
                : '';

          state.status = res.status;
          state.statusText = typeof res.statusText === 'string' ? res.statusText : '';
          state.responseHeaders = res.headers && typeof res.headers === 'object' ? res.headers : {};
          state.responseURL = reqInfo.parsedUrl.href;

          state.readyState = 2;
          dispatchXhrEvent(xhr, 'readystatechange');
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }

          state.responseText = bodyStr;
          state.response = reqInfo.responseType === 'json' ? null : bodyStr;
          state.readyState = 3;
          dispatchXhrEvent(xhr, 'readystatechange');
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }

          state.response = computeXhrResponse(reqInfo.responseType, bodyStr);
          state.readyState = 4;
          dispatchXhrEvent(xhr, 'readystatechange');
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }
          dispatchXhrEvent(xhr, 'load');
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }
          dispatchXhrEvent(xhr, 'loadend');
        },
        function (err) {
          if (!state.inFlight || !isCurrentXhrState(xhr, state)) {
            return;
          }
          state.inFlight = false;
          cleanupXhrRuntime(state);
          if (
            err &&
            (err.code === 'unsupported_response_content_type' ||
              err.code === 'invalid_response_encoding')
          ) {
            notifyShimNotice(host, 'unsupported_response');
          }

          state.readyState = 4;
          state.status = 0;
          state.statusText = '';
          state.responseText = '';
          state.response = reqInfo.responseType === 'json' ? null : '';
          state.responseURL = '';
          dispatchXhrEvent(xhr, 'readystatechange');
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }

          if (
            timeoutMs > 0 &&
            err &&
            (err.code === 'request_timeout' || err.name === 'TimeoutError')
          ) {
            dispatchXhrEvent(xhr, 'timeout');
          } else {
            dispatchXhrEvent(xhr, 'error');
          }
          if (!isCurrentXhrState(xhr, state)) {
            return;
          }
          dispatchXhrEvent(xhr, 'loadend');
        }
      );
    }
  }
})();
