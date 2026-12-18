/* =====================================================================
   Ocenka Platform — form & async helpers.
   Exposed as window.Forms.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* useAsync: cancellable server-state loader                          */
  /* ------------------------------------------------------------------ */

  function useAsync(loader, deps, options) {
    var opts = options || {};
    var initial = opts.initial === undefined ? null : opts.initial;
    var stateResult = React.useState({ status: initial == null ? 'loading' : 'ready', data: initial, error: null });
    var state = stateResult[0];
    var setState = stateResult[1];
    var tickResult = React.useState(0);
    var tick = tickResult[0];
    var setTick = tickResult[1];
    var mounted = React.useRef(true);
    var loaderRef = React.useRef(loader);
    loaderRef.current = loader;

    React.useEffect(function () {
      mounted.current = true;
      return function () {
        mounted.current = false;
      };
    }, []);

    React.useEffect(function () {
      var controller = new AbortController();
      var alive = true;
      setState(function (previous) {
        return {
          status: previous.data == null ? 'loading' : 'refreshing',
          data: previous.data,
          error: null
        };
      });
      Promise.resolve()
        .then(function () { return loaderRef.current(controller.signal); })
        .then(function (data) {
          if (!alive) return;
          setState({ status: 'ready', data: data, error: null });
        })
        .catch(function (error) {
          if (!alive || API.isAbort(error)) return;
          setState(function (previous) {
            return { status: 'error', data: previous.data, error: error };
          });
        });
      return function () {
        alive = false;
        controller.abort();
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, (deps || []).concat([tick]));

    var reload = React.useCallback(function () {
      setTick(function (value) { return value + 1; });
    }, []);

    return {
      status: state.status,
      data: state.data,
      error: state.error,
      loading: state.status === 'loading',
      refreshing: state.status === 'refreshing',
      reload: reload,
      setData: function (data) {
        setState({ status: 'ready', data: data, error: null });
      }
    };
  }

  /* ------------------------------------------------------------------ */
  /* useForm: values, client validation, server field errors, dirty     */
  /* ------------------------------------------------------------------ */

  function useForm(options) {
    var opts = options || {};
    var keyRef = React.useRef(null);
    if (!keyRef.current) keyRef.current = opts.key || 'form-' + Math.random().toString(36).slice(2, 8);
    var key = keyRef.current;
    var optionsRef = React.useRef(opts);
    optionsRef.current = opts;

    var valuesState = React.useState(opts.initial || {});
    var values = valuesState[0];
    var setValues = valuesState[1];
    var errorsState = React.useState({});
    var errors = errorsState[0];
    var setErrors = errorsState[1];
    var bannerState = React.useState(null);
    var banner = bannerState[0];
    var setBanner = bannerState[1];
    var submittingState = React.useState(false);
    var submitting = submittingState[0];
    var setSubmitting = submittingState[1];
    var dirtyState = React.useState(false);
    var dirty = dirtyState[0];
    var setDirty = dirtyState[1];
    var initialRef = React.useRef(opts.initial || {});

    React.useEffect(function () {
      window.Guard.setDirty(key, dirty);
      return function () { window.Guard.setDirty(key, false); };
    }, [dirty, key]);

    var focusFirstInvalid = function () {
      window.setTimeout(function () {
        var node = document.querySelector('[aria-invalid="true"]');
        if (node && node.focus) node.focus();
      }, 30);
    };

    function setField(name, value) {
      setValues(function (previous) {
        var next = Object.assign({}, previous);
        next[name] = value;
        return next;
      });
      setErrors(function (previous) {
        if (!previous[name]) return previous;
        var next = Object.assign({}, previous);
        delete next[name];
        return next;
      });
      setDirty(true);
    }

    function setFieldValues(patch) {
      setValues(function (previous) { return Object.assign({}, previous, patch); });
      setDirty(true);
    }

    function reset(nextValues) {
      var base = nextValues || initialRef.current;
      initialRef.current = base;
      setValues(base);
      setErrors({});
      setBanner(null);
      setDirty(false);
    }

    function applyServerError(error) {
      if (!error || API.isAbort(error)) return;
      var fieldErrors = API.fieldErrorMap(error);
      if (Object.keys(fieldErrors).length) {
        setErrors(function (previous) { return Object.assign({}, previous, fieldErrors); });
        focusFirstInvalid();
      }
      // 409 — это не только конфликт ревизий: сервер использует его и для
      // нарушений workflow (например, расчёт при статусе DRAFT или
      // нерассмотренные аналоги). Панель «Конфликт версий» показываем только
      // для настоящего revision_conflict, иначе — обычный текст ошибки.
      var conflict = error.code === 'revision_conflict' || error.code === 'conflict' ||
        (Array.isArray(error.fieldErrors) && error.fieldErrors.some(function (f) { return f && f.code === 'revision_conflict'; }));
      setBanner({
        message: API.errorText(error),
        title: conflict ? 'Конфликт версий' : 'Не удалось выполнить',
        traceId: error.traceId || '',
        status: error.status || 0,
        code: error.code || '',
        fieldErrors: error.fieldErrors || [],
        conflict: !!conflict
      });
      return fieldErrors;
    }

    async function submit(event) {
      if (event && event.preventDefault) event.preventDefault();
      var current = optionsRef.current;
      var validate = current.validate;
      var validationErrors = validate ? validate(values, current) || {} : {};
      if (Object.keys(validationErrors).length) {
        setErrors(validationErrors);
        setBanner(null);
        focusFirstInvalid();
        return { ok: false, errors: validationErrors };
      }
      setSubmitting(true);
      setBanner(null);
      try {
        var answer = await current.onSubmit(values, {
          setBanner: setBanner,
          setErrors: setErrors,
          setValues: setValues,
          reset: reset
        });
        if (!answer || answer.keepDirty !== true) setDirty(false);
        return { ok: true, result: answer };
      } catch (error) {
        if (API.isAbort(error)) return { ok: false, aborted: true };
        applyServerError(error);
        return { ok: false, error: error };
      } finally {
        setSubmitting(false);
      }
    }

    return {
      key: key,
      values: values,
      errors: errors,
      banner: banner,
      submitting: submitting,
      dirty: dirty,
      setField: setField,
      setFieldValues: setFieldValues,
      setValues: setValues,
      setErrors: setErrors,
      setBanner: setBanner,
      setDirty: setDirty,
      reset: reset,
      submit: submit,
      handleSubmit: submit,
      applyServerError: applyServerError,
      clearBanner: function () { setBanner(null); }
    };
  }

  /* ------------------------------------------------------------------ */
  /* Validation helpers                                                 */
  /* ------------------------------------------------------------------ */

  function required(value, message) {
    return U.empty(value) ? message || 'Обязательное поле.' : '';
  }

  function maxLen(value, limit, message) {
    return U.maxLength(value) > limit ? message || 'Не больше ' + limit + ' символов.' : '';
  }

  function dateISO(value, message) {
    return U.empty(value) || U.isDateISO(value) ? '' : message || 'Укажите дату в формате ГГГГ-ММ-ДД.';
  }

  function decimal(value, message) {
    return U.empty(value) || U.DECIMAL_RE.test(String(value).trim()) ? '' : message || 'Введите число.';
  }

  function integer(value, min, max, message) {
    if (U.empty(value)) return '';
    var num = Number(value);
    if (!Number.isInteger(num)) return message || 'Введите целое число.';
    if (min != null && num < min) return 'Значение не меньше ' + min + '.';
    if (max != null && num > max) return 'Значение не больше ' + max + '.';
    return '';
  }

  function collect() {
    var result = {};
    for (var i = 0; i < arguments.length; i += 1) {
      var pair = arguments[i];
      if (!pair) continue;
      var field = pair[0];
      var message = pair[1];
      if (message && !result[field]) result[field] = message;
    }
    return result;
  }

  /* ------------------------------------------------------------------ */
  /* Shared form UI                                                     */
  /* ------------------------------------------------------------------ */

  function FormActions(props) {
    return h('div', { className: 'row row--end', style: { marginTop: 6 } }, props.children);
  }

  function serverRevisionOf(error) {
    var fields = (error && error.fieldErrors) || [];
    for (var i = 0; i < fields.length; i += 1) {
      var match = /(\d+)/.exec((fields[i] && fields[i].message) || '');
      if (match) return Number(match[1]);
    }
    return null;
  }

  function ConflictPanel(props) {
    var error = props.error;
    if (!error || !error.conflict) return null;
    // Показываем ревизию сервера, а не клиентскую: именно она объясняет,
    // насколько данные ушли вперёд.
    var serverRevision = serverRevisionOf(error);
    var shownRevision = serverRevision == null ? props.revision : serverRevision;
    return h(
      P.Banner,
      {
        tone: 'warning',
        title: 'Конфликт версий: данные уже изменились',
        actions: [
          h(
            P.Button,
            { key: 'reload', variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }), onClick: props.onReload },
            'Перечитать данные'
          ),
          h(
            P.Button,
            { key: 'dismiss', variant: 'ghost', size: 'sm', onClick: props.onDismiss || props.onReload },
            'Закрыть'
          )
        ]
      },
      h(
        'div',
        null,
        'Ваши изменения не отправлены. Серверная версия объекта новее (r' + (shownRevision == null ? '?' : shownRevision) + '). ',
        'Перечитайте данные, чтобы увидеть актуальное состояние, и внесите правки заново.'
      )
    );
  }

  function RevisionBadge(props) {
    if (props.revision == null) return null;
    return h(
      P.Badge,
      { tone: 'outline', title: 'Ревизия объекта для оптимистической блокировки (expected_revision)', className: 'mono' },
      'r' + props.revision
    );
  }

  function EmptyHint(props) {
    return h('p', { className: 'muted small', style: { margin: 0 } }, props.children);
  }

  /* ------------------------------------------------------------------ */
  /* useConfirm: promise-based confirmation dialog                      */
  /* ------------------------------------------------------------------ */

  function useConfirm() {
    var stateResult = React.useState(null);
    var state = stateResult[0];
    var setState = stateResult[1];
    var resolver = React.useRef(null);

    function ask(options) {
      return new Promise(function (resolve) {
        resolver.current = resolve;
        setState(options || {});
      });
    }

    function finish(value) {
      setState(null);
      var resolve = resolver.current;
      resolver.current = null;
      if (resolve) resolve(value);
    }

    var dialog = h(P.ConfirmDialog, {
      open: !!state,
      title: (state && state.title) || 'Подтвердите действие',
      subtitle: state && state.subtitle,
      message: (state && state.message) || '',
      confirmLabel: (state && state.confirmLabel) || 'Подтвердить',
      cancelLabel: (state && state.cancelLabel) || 'Отмена',
      tone: (state && state.tone) || 'primary',
      busy: !!(state && state.busy),
      onConfirm: function () { finish(true); },
      onCancel: function () { finish(false); }
    });

    return [dialog, ask, finish];
  }

  /* ------------------------------------------------------------------ */
  /* Debounced value (search inputs)                                    */
  /* ------------------------------------------------------------------ */

  function useDebounced(value, delay) {
    var stateResult = React.useState(value);
    var debounced = stateResult[0];
    var setDebounced = stateResult[1];
    React.useEffect(function () {
      var timer = window.setTimeout(function () { setDebounced(value); }, delay == null ? 300 : delay);
      return function () { window.clearTimeout(timer); };
    }, [value, delay]);
    return debounced;
  }

  /* ------------------------------------------------------------------ */
  /* Document title                                                     */
  /* ------------------------------------------------------------------ */

  function useTitle(title) {
    React.useEffect(function () {
      var base = 'Оценка PRO — рабочее пространство оценщика';
      document.title = title ? title + ' — Оценка PRO' : base;
      return function () { document.title = base; };
    }, [title]);
  }

  window.Forms = {
    useAsync: useAsync,
    useForm: useForm,
    useConfirm: useConfirm,
    useDebounced: useDebounced,
    useTitle: useTitle,
    required: required,
    maxLen: maxLen,
    dateISO: dateISO,
    decimal: decimal,
    integer: integer,
    collect: collect,
    FormActions: FormActions,
    ConflictPanel: ConflictPanel,
    RevisionBadge: RevisionBadge,
    EmptyHint: EmptyHint
  };
})();
