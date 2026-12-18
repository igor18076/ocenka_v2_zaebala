/* =====================================================================
   Ocenka Platform — API client for the external core API (/api/v1).
   Plain ES2019, no build step. Attached to window.API.

   Contract: contracts/openapi/core.v1.yaml
   - cookie session (same origin), credentials: 'same-origin'
   - RFC 9457 Problem Details  {code, detail, title, status, trace_id, field_errors}
   - bounded retry for GET only (network / 5xx / 429), never for mutations
   - every request aborts on screen unmount (AbortController passed by caller)
   - Idempotency-Key on mutating requests with a body
   ===================================================================== */
(function () {
  'use strict';

  var BASE = '/api/v1';
  var DEFAULT_TIMEOUT_MS = 30000;
  var DEFAULT_RETRIES = 2;

  /* ------------------------------------------------------------------ */
  /* Error type                                                          */
  /* ------------------------------------------------------------------ */

  function ApiError(problem, options) {
    var opts = options || {};
    var message = problem && problem.message ? problem.message : (problem && problem.title) || 'Ошибка запроса';
    Error.call(this, message);
    this.name = 'ApiError';
    this.message = message;
    this.status = opts.status || (problem && problem.status) || 0;
    this.code = (problem && problem.code) || opts.code || 'unknown_error';
    this.title = (problem && problem.title) || '';
    this.detail = (problem && problem.detail) || '';
    this.traceId = (problem && problem.trace_id) || '';
    this.fieldErrors = (problem && problem.field_errors) || [];
    this.problem = problem || null;
    this.aborted = !!opts.aborted;
    this.timeout = !!opts.timeout;
    this.method = opts.method || '';
    this.path = opts.path || '';
  }

  ApiError.prototype = Object.create(Error.prototype);
  ApiError.prototype.constructor = ApiError;

  /* ------------------------------------------------------------------ */
  /* Helpers                                                             */
  /* ------------------------------------------------------------------ */

  function uuid() {
    if (window.crypto && typeof window.crypto.randomUUID === 'function') {
      return window.crypto.randomUUID();
    }
    var bytes = new Uint8Array(16);
    if (window.crypto && window.crypto.getRandomValues) {
      window.crypto.getRandomValues(bytes);
    } else {
      for (var i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
    }
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    var hex = Array.prototype.map.call(bytes, function (b) { return b.toString(16).padStart(2, '0'); }).join('');
    return hex.slice(0, 8) + '-' + hex.slice(8, 12) + '-' + hex.slice(12, 16) + '-' + hex.slice(16, 20) + '-' + hex.slice(20);
  }

  function buildUrl(path, query) {
    var url = path.indexOf('/api/v1') === 0 ? path : BASE + (path.charAt(0) === '/' ? path : '/' + path);
    if (!query) return url;
    var params = [];
    Object.keys(query).forEach(function (key) {
      var value = query[key];
      if (value == null || value === '') return;
      if (Array.isArray(value)) {
        value.forEach(function (item) {
          if (item != null && item !== '') params.push(encodeURIComponent(key) + '=' + encodeURIComponent(item));
        });
        return;
      }
      params.push(encodeURIComponent(key) + '=' + encodeURIComponent(value));
    });
    if (!params.length) return url;
    return url + (url.indexOf('?') === -1 ? '?' : '&') + params.join('&');
  }

  function retryableStatus(status) {
    return status === 429 || status === 502 || status === 503 || status === 504 || status >= 500;
  }

  function sleep(ms) {
    return new Promise(function (resolve) { window.setTimeout(resolve, ms); });
  }

  function backoffDelay(attempt) {
    return 350 * Math.pow(2, attempt) + Math.floor(Math.random() * 200);
  }

  function readProblem(bodyText, status) {
    var problem = null;
    if (bodyText) {
      try {
        var parsed = JSON.parse(bodyText);
        if (parsed && typeof parsed === 'object') problem = parsed;
      } catch (error) {
        problem = null;
      }
    }
    if (!problem) {
      problem = { title: 'Ошибка ' + status, status: status, code: 'http_' + status };
    }
    if (!problem.status) problem.status = status;
    if (!problem.code) problem.code = 'http_' + status;
    if (!problem.field_errors && problem.fieldErrors) problem.field_errors = problem.fieldErrors;
    return problem;
  }

  function isJsonResponse(response) {
    var type = (response.headers.get('content-type') || '').toLowerCase();
    return type.indexOf('json') !== -1;
  }

  /* Combine caller abort signal with a timeout into a single controller. */
  function makeAbortScope(callerSignal, timeoutMs) {
    var controller = new AbortController();
    var timedOut = false;
    var timer = null;
    var onAbort = function () { controller.abort(); };

    if (timeoutMs && timeoutMs > 0) {
      timer = window.setTimeout(function () {
        timedOut = true;
        controller.abort();
      }, timeoutMs);
    }
    if (callerSignal) {
      if (callerSignal.aborted) controller.abort();
      else callerSignal.addEventListener('abort', onAbort, { once: true });
    }
    return {
      signal: controller.signal,
      didTimeout: function () { return timedOut; },
      cleanup: function () {
        if (timer) window.clearTimeout(timer);
        if (callerSignal) callerSignal.removeEventListener('abort', onAbort);
      }
    };
  }

  function notifyUnauthorized(problem) {
    try {
      window.dispatchEvent(new CustomEvent('api:unauthorized', { detail: { problem: problem } }));
    } catch (error) {
      /* CustomEvent is always available in supported browsers */
    }
  }

  /* ------------------------------------------------------------------ */
  /* Core request                                                        */
  /* ------------------------------------------------------------------ */

  async function request(path, options) {
    var opts = options || {};
    var method = (opts.method || 'GET').toUpperCase();
    var isRead = method === 'GET' || method === 'HEAD';
    var maxRetries = isRead ? (opts.retries == null ? DEFAULT_RETRIES : opts.retries) : 0;
    var timeoutMs = opts.timeoutMs == null ? DEFAULT_TIMEOUT_MS : opts.timeoutMs;

    var headers = Object.assign({ Accept: 'application/json' }, opts.headers || {});
    var body;
    if (opts.body !== undefined && opts.body !== null) {
      if (opts.formData) {
        body = opts.formData;
      } else {
        headers['Content-Type'] = 'application/json';
        body = JSON.stringify(opts.body);
      }
    }
    if (!isRead && opts.idempotency !== false) {
      headers['X-Idempotency-Key'] = opts.idempotencyKey || uuid();
    }

    var attempt = 0;
    var lastError = null;

    while (attempt <= maxRetries) {
      var scope = makeAbortScope(opts.signal, timeoutMs);
      var response = null;
      try {
        response = await fetch(buildUrl(path, opts.query), {
          method: method,
          headers: headers,
          body: body,
          credentials: 'same-origin',
          cache: 'no-store',
          signal: scope.signal
        });
      } catch (error) {
        scope.cleanup();
        var wasAborted = (opts.signal && opts.signal.aborted) || error.name === 'AbortError';
        if (wasAborted && !scope.didTimeout()) {
          throw new ApiError({ code: 'aborted', title: 'Запрос отменён' }, {
            code: 'aborted',
            aborted: true,
            method: method,
            path: path
          });
        }
        if (scope.didTimeout()) {
          lastError = new ApiError(
            { code: 'timeout', title: 'Превышено время ожидания', message: 'Превышено время ожидания ответа сервера.' },
            { code: 'timeout', timeout: true, method: method, path: path }
          );
        } else {
          lastError = new ApiError(
            { code: 'network_error', title: 'Нет связи с сервером', message: 'Нет связи с сервером. Проверьте подключение.' },
            { code: 'network_error', method: method, path: path }
          );
        }
        if (attempt < maxRetries) {
          await sleep(backoffDelay(attempt));
          attempt += 1;
          continue;
        }
        throw lastError;
      }

      scope.cleanup();
      var text = '';
      try {
        text = await response.text();
      } catch (readError) {
        if (opts.signal && opts.signal.aborted) {
          throw new ApiError({ code: 'aborted', title: 'Запрос отменён' }, { aborted: true, method: method, path: path });
        }
        text = '';
      }

      if (response.ok) {
        if (response.status === 204 || response.status === 205) return null;
        if (!text) return null;
        if (isJsonResponse(response) || /^\s*[[{]/.test(text)) {
          try {
            return JSON.parse(text);
          } catch (parseError) {
            throw new ApiError(
              { code: 'invalid_response', title: 'Некорректный ответ сервера', message: 'Сервер вернул некорректный JSON.' },
              { status: response.status, method: method, path: path }
            );
          }
        }
        return text;
      }

      var problem = readProblem(text, response.status);
      if (response.status === 401 && path.indexOf('/auth/logout') === -1) {
        notifyUnauthorized(problem);
      }
      lastError = new ApiError(problem, {
        status: response.status,
        method: method,
        path: path
      });

      if (isRead && attempt < maxRetries && retryableStatus(response.status)) {
        var retryAfter = Number(response.headers.get('retry-after'));
        var wait = isFinite(retryAfter) && retryAfter > 0 ? Math.min(retryAfter * 1000, 5000) : backoffDelay(attempt);
        await sleep(wait);
        attempt += 1;
        continue;
      }
      throw lastError;
    }

    throw lastError || new ApiError({ code: 'unknown_error', title: 'Неизвестная ошибка' });
  }

  /* ------------------------------------------------------------------ */
  /* Downloads                                                           */
  /* ------------------------------------------------------------------ */

  async function download(path, options) {
    var opts = options || {};
    var timeoutMs = opts.timeoutMs == null ? 120000 : opts.timeoutMs;
    var scope = makeAbortScope(opts.signal, timeoutMs);
    var response;
    try {
      response = await fetch(buildUrl(path, opts.query), {
        method: 'GET',
        headers: { Accept: opts.accept || '*/*' },
        credentials: 'same-origin',
        cache: 'no-store',
        signal: scope.signal
      });
    } catch (error) {
      scope.cleanup();
      if ((opts.signal && opts.signal.aborted) || error.name === 'AbortError') {
        throw new ApiError({ code: 'aborted', title: 'Запрос отменён' }, { aborted: true, path: path });
      }
      throw new ApiError(
        { code: 'network_error', title: 'Нет связи с сервером', message: 'Не удалось скачать файл: нет связи с сервером.' },
        { code: 'network_error', path: path }
      );
    }
    scope.cleanup();

    if (!response.ok) {
      var text = '';
      try {
        text = await response.text();
      } catch (error) {
        text = '';
      }
      var problem = readProblem(text, response.status);
      if (response.status === 401) notifyUnauthorized(problem);
      throw new ApiError(problem, { status: response.status, path: path });
    }

    var blob = await response.blob();
    return {
      blob: blob,
      filename: U.filenameFromDisposition(response.headers.get('content-disposition'), opts.fallbackName || 'download'),
      contentType: response.headers.get('content-type') || 'application/octet-stream',
      etag: response.headers.get('etag') || ''
    };
  }

  /* ------------------------------------------------------------------ */
  /* Upload (multipart, progress)                                        */
  /* ------------------------------------------------------------------ */

  function upload(path, formData, options) {
    var opts = options || {};
    return new Promise(function (resolve, reject) {
      var xhr = new XMLHttpRequest();
      var finished = false;
      var onAbort = null;

      function fail(problem, status, extra) {
        if (finished) return;
        finished = true;
        reject(new ApiError(problem, Object.assign({ status: status, path: path }, extra || {})));
      }

      xhr.open('POST', buildUrl(path, opts.query), true);
      xhr.withCredentials = true;
      xhr.responseType = 'text';
      xhr.setRequestHeader('Accept', 'application/json');
      xhr.setRequestHeader('X-Idempotency-Key', opts.idempotencyKey || uuid());
      if (opts.timeoutMs) xhr.timeout = opts.timeoutMs;

      xhr.upload.onprogress = function (event) {
        if (!event.lengthComputable || typeof opts.onProgress !== 'function') return;
        opts.onProgress({
          loaded: event.loaded,
          total: event.total,
          percent: Math.min(100, Math.round((event.loaded / event.total) * 100))
        });
      };

      xhr.onload = function () {
        if (finished) return;
        if (xhr.status >= 200 && xhr.status < 300) {
          finished = true;
          var body = xhr.responseText;
          if (!body) return resolve(null);
          try {
            resolve(JSON.parse(body));
          } catch (error) {
            resolve(body);
          }
          return;
        }
        var problem = readProblem(xhr.responseText, xhr.status);
        if (xhr.status === 401) notifyUnauthorized(problem);
        fail(problem, xhr.status);
      };

      xhr.onerror = function () {
        fail(
          { code: 'network_error', title: 'Нет связи с сервером', message: 'Загрузка прервана: нет связи с сервером.' },
          { code: 'network_error' }
        );
      };

      xhr.ontimeout = function () {
        fail(
          { code: 'timeout', title: 'Превышено время ожидания', message: 'Загрузка файла заняла слишком много времени.' },
          { code: 'timeout', timeout: true }
        );
      };

      xhr.onabort = function () {
        fail({ code: 'aborted', title: 'Загрузка отменена' }, { aborted: true });
      };

      if (opts.signal) {
        if (opts.signal.aborted) {
          return fail({ code: 'aborted', title: 'Загрузка отменена' }, { aborted: true });
        }
        onAbort = function () { xhr.abort(); };
        opts.signal.addEventListener('abort', onAbort, { once: true });
      }

      var cleanup = function () {
        if (opts.signal && onAbort) opts.signal.removeEventListener('abort', onAbort);
      };
      xhr.addEventListener('loadend', cleanup);

      try {
        xhr.send(formData);
      } catch (error) {
        cleanup();
        fail({ code: 'network_error', title: 'Не удалось отправить файл' }, { code: 'network_error' });
      }
    });
  }

  /* ------------------------------------------------------------------ */
  /* Jobs: 202 + polling (contract: GET /jobs/{id})                      */
  /* ------------------------------------------------------------------ */

  function isTerminalJob(job) {
    return !!job && U.JOB_TERMINAL.indexOf(job.status) !== -1;
  }

  async function waitForJob(jobId, options) {
    var opts = options || {};
    var intervalMs = opts.intervalMs || 1500;
    var timeoutMs = opts.timeoutMs == null ? 15 * 60 * 1000 : opts.timeoutMs;
    var startedAt = Date.now();
    var lastJob = null;

    while (true) {
      if (opts.signal && opts.signal.aborted) {
        throw new ApiError({ code: 'aborted', title: 'Опрос задания отменён' }, { aborted: true, path: '/jobs/' + jobId });
      }
      lastJob = await request('/jobs/' + encodeURIComponent(jobId), {
        signal: opts.signal,
        timeoutMs: 15000,
        retries: 1
      });
      if (typeof opts.onUpdate === 'function') opts.onUpdate(lastJob);
      if (isTerminalJob(lastJob)) return lastJob;
      if (Date.now() - startedAt > timeoutMs) {
        throw new ApiError(
          {
            code: 'job_timeout',
            title: 'Задание выполняется слишком долго',
            message: 'Задание не завершилось за отведённое время. Проверьте его состояние позже.',
            trace_id: ''
          },
          { code: 'job_timeout', path: '/jobs/' + jobId }
        );
      }
      await sleep(intervalMs);
    }
  }

  /* ------------------------------------------------------------------ */
  /* Human-readable Russian messages for Problem Details                 */
  /* ------------------------------------------------------------------ */

  var CODE_MESSAGES = {
    unauthenticated: 'Сессия истекла. Войдите в систему заново.',
    forbidden: 'Недостаточно прав для этой операции.',
    not_found: 'Объект не найден или недоступен.',
    conflict: 'Конфликт версий: данные уже изменились. Перечитайте и повторите.',
    revision_conflict: 'Конфликт версий: данные уже изменились. Перечитайте и повторите.',
    validation_failed: 'Проверьте заполнение полей формы.',
    validation_error: 'Проверьте заполнение полей формы.',
    rate_limited: 'Слишком много запросов. Подождите и повторите.',
    payload_too_large: 'Файл слишком большой для загрузки.',
    unsupported_media_type: 'Этот тип файла не принимается.',
    precondition_failed: 'Версия объекта изменилась. Перечитайте данные.',
    invalid_state: 'Действие недоступно в текущем состоянии проекта.',
    quota_exceeded: 'Превышена квота или лимит мест.',
    license_required: 'Для операции нужна назначенная лицензия.',
    evidence_missing: 'Не хватает подтверждённых фактов для этого действия.',
    validation_blocked: 'Проверка не пройдена: устраните ошибки.',
    idempotency_conflict: 'Повторный запрос с тем же ключом и другими данными отклонён.',
    network_error: 'Нет связи с сервером. Проверьте подключение.',
    timeout: 'Превышено время ожидания ответа сервера.',
    invalid_response: 'Сервер вернул некорректный ответ.',
    job_timeout: 'Задание не завершилось за отведённое время.',
    aborted: 'Запрос отменён.',
    unknown_error: 'Неизвестная ошибка.'
  };

  var STATUS_MESSAGES = {
    400: 'Некорректный запрос.',
    401: 'Требуется вход в систему.',
    403: 'Недостаточно прав для этой операции.',
    404: 'Объект не найден или недоступен.',
    409: 'Конфликт версий: данные уже изменились. Перечитайте и повторите.',
    412: 'Версия объекта изменилась. Перечитайте данные.',
    413: 'Файл слишком большой для загрузки.',
    415: 'Этот тип файла не принимается.',
    422: 'Проверьте заполнение полей формы.',
    429: 'Слишком много запросов. Подождите и повторите.',
    500: 'Внутренняя ошибка сервера. Повторите позже.',
    502: 'Сервис временно недоступен. Повторите позже.',
    503: 'Сервис временно недоступен. Повторите позже.',
    504: 'Сервис не ответил вовремя. Повторите позже.'
  };

  function humanMessage(error) {
    if (!error) return 'Неизвестная ошибка.';
    if (error.name !== 'ApiError') return error.message || String(error);
    if (error.aborted) return CODE_MESSAGES.aborted;
    var byCode = error.code && CODE_MESSAGES[error.code];
    if (byCode) return byCode;
    // ProblemBanner пересобирает облегчённый объект ошибки из form.banner
    // (message уже прошёл errorText, detail/fieldErrors могут отсутствовать).
    // Если message — уже готовый русский текст ошибки, не подменяем его общим
    // сообщением по HTTP-статусу (иначе любой 409 снова стал бы «Конфликтом
    // версий»). Для «сырых» ApiError message обычно английский title и сюда
    // не попадает.
    if (error.message && /[А-Яа-яЁё]/.test(error.message) && error.message !== error.title) {
      return error.message;
    }
    // 409/412 — не всегда конфликт ревизий: workflow-отказы (статус проекта,
    // неутверждённые факты/аналоги, архив и т.п.) приходят с тем же статусом,
    // но с конкретным русским detail. Показываем его, а не общий «Конфликт
    // версий»; панель ConflictPanel остаётся только для revision_conflict.
    var conflictCodes = { conflict: true, revision_conflict: true, precondition_failed: true };
    if ((error.status === 409 || error.status === 412) && !conflictCodes[error.code] &&
        error.detail && /[А-Яа-яЁё]/.test(error.detail)) {
      return error.detail;
    }
    if (error.status && STATUS_MESSAGES[error.status]) return STATUS_MESSAGES[error.status];
    if (error.title && /[А-Яа-яЁё]/.test(error.title)) return error.title;
    return error.title || 'Не удалось выполнить запрос.';
  }

  /* Maps server field_errors to a {field: message} object. */
  function fieldErrorMap(error) {
    var map = {};
    if (!error || !error.fieldErrors) return map;
    error.fieldErrors.forEach(function (item) {
      if (!item) return;
      var field = item.field || '_';
      if (!map[field]) map[field] = item.message || 'Некорректное значение.';
    });
    return map;
  }

  function isAbort(error) {
    return !!error && (error.aborted === true || error.name === 'AbortError');
  }

  function errorText(error) {
    var message = humanMessage(error);
    if (error && error.name === 'ApiError' && error.detail && /[А-Яа-яЁё]/.test(error.detail) && error.detail !== message) {
      return message + ' ' + error.detail;
    }
    return message;
  }

  /* ------------------------------------------------------------------ */
  /* Public API                                                          */
  /* ------------------------------------------------------------------ */

  window.API = {
    BASE: BASE,
    ApiError: ApiError,
    request: request,
    get: function (path, options) { return request(path, Object.assign({ method: 'GET' }, options || {})); },
    post: function (path, body, options) { return request(path, Object.assign({ method: 'POST', body: body }, options || {})); },
    patch: function (path, body, options) { return request(path, Object.assign({ method: 'PATCH', body: body }, options || {})); },
    put: function (path, body, options) { return request(path, Object.assign({ method: 'PUT', body: body }, options || {})); },
    del: function (path, options) { return request(path, Object.assign({ method: 'DELETE' }, options || {})); },
    upload: upload,
    download: download,
    waitForJob: waitForJob,
    isTerminalJob: isTerminalJob,
    isAbort: isAbort,
    humanMessage: humanMessage,
    errorText: errorText,
    fieldErrorMap: fieldErrorMap,
    uuid: uuid,
    buildUrl: buildUrl,
    loginUrl: BASE + '/auth/login',
    logout: function () { return request('/auth/logout', { method: 'POST', idempotency: false }); }
  };
})();
