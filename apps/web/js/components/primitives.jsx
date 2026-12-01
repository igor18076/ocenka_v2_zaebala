/* =====================================================================
   Ocenka Platform — UI primitives.
   Visual language mirrors ui_kits/ocenka-app-v2 + components/ui.css:
   same class names, same tokens, no external component runtime.
   Exposed as window.P.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function classNames() {
    return U.cx.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Icons (lucide, vendored)                                           */
  /* ------------------------------------------------------------------ */

  function pascalName(name) {
    return String(name || '')
      .split(/[-_\s]+/)
      .filter(Boolean)
      .map(function (part) { return part.charAt(0).toUpperCase() + part.slice(1); })
      .join('');
  }

  function Icon(props) {
    var name = props.name;
    var size = props.size || 18;
    var strokeWidth = props.strokeWidth || 2;
    var title = props.title;
    var ref = React.useRef(null);

    React.useEffect(function () {
      var host = ref.current;
      if (!host) return;
      var lucide = window.lucide;
      var node = lucide && lucide.icons ? lucide.icons[pascalName(name)] : null;
      if (!node) {
        host.replaceChildren();
        return;
      }
      var svg = lucide.createElement(node);
      svg.setAttribute('width', String(size));
      svg.setAttribute('height', String(size));
      svg.setAttribute('stroke-width', String(strokeWidth));
      svg.style.width = '100%';
      svg.style.height = '100%';
      if (title) {
        svg.setAttribute('role', 'img');
        svg.setAttribute('aria-label', title);
      } else {
        svg.setAttribute('aria-hidden', 'true');
        svg.removeAttribute('role');
      }
      host.replaceChildren(svg);
    }, [name, size, strokeWidth, title]);

    var style = Object.assign({ display: 'inline-flex', width: size, height: size, flex: 'none' }, props.style || {});
    return h('span', {
      ref: ref,
      'aria-hidden': title ? undefined : 'true',
      className: classNames('icon', props.className),
      style: style
    });
  }

  /* ------------------------------------------------------------------ */
  /* Buttons                                                            */
  /* ------------------------------------------------------------------ */

  function Button(props) {
    var variant = props.variant || 'primary';
    var size = props.size || 'md';
    var loading = !!props.loading;
    var iconLeft = props.iconLeft;
    var iconRight = props.iconRight;
    var className = props.className;
    var children = props.children;
    var rest = Object.assign({}, props);
    delete rest.variant;
    delete rest.size;
    delete rest.loading;
    delete rest.iconLeft;
    delete rest.iconRight;
    delete rest.children;
    delete rest.className;
    delete rest.block;
    delete rest.tone;

    var cls = classNames(
      'ock-btn',
      'ock-btn--' + variant,
      size === 'sm' ? 'ock-btn--sm' : '',
      size === 'lg' ? 'ock-btn--lg' : '',
      props.block ? 'ock-btn--block' : '',
      className
    );
    return h(
      'button',
      Object.assign({ type: 'button', className: cls, disabled: props.disabled || loading }, rest),
      loading ? h('span', { className: 'spinner', 'aria-hidden': 'true' }) : iconLeft ? h('span', { className: 'ock-btn__icon', 'aria-hidden': 'true' }, iconLeft) : null,
      children,
      !loading && iconRight ? h('span', { className: 'ock-btn__icon', 'aria-hidden': 'true' }, iconRight) : null
    );
  }

  function IconButton(props) {
    var rest = Object.assign({}, props);
    delete rest.children;
    delete rest.bordered;
    delete rest.size;
    delete rest.className;
    delete rest.label;
    return h(
      'button',
      Object.assign(
        {
          type: 'button',
          className: classNames('ock-iconbtn', props.size === 'sm' ? 'ock-iconbtn--sm' : '', props.bordered ? 'ock-iconbtn--bordered' : '', props.className)
        },
        rest
      ),
      props.children
    );
  }

  /* ------------------------------------------------------------------ */
  /* Surfaces & labels                                                  */
  /* ------------------------------------------------------------------ */

  function Card(props) {
    var rest = Object.assign({}, props);
    delete rest.title;
    delete rest.actions;
    delete rest.children;
    delete rest.noPad;
    delete rest.footer;
    delete rest.className;
    var header = props.title != null || props.actions != null;
    return h(
      'section',
      Object.assign({ className: classNames('ock-card', props.className) }, rest),
      header
        ? h(
            'div',
            { className: 'ock-card__header' },
            typeof props.title === 'string' ? h('h2', { className: 'ock-card__title' }, props.title) : props.title,
            props.actions ? h('div', { className: 'ock-card__actions' }, props.actions) : null
          )
        : null,
      props.noPad ? props.children : h('div', { className: 'ock-card__body' }, props.children),
      props.footer ? h('div', { className: 'ock-card__header' }, props.footer) : null
    );
  }

  function Badge(props) {
    return h(
      'span',
      { className: classNames('ock-badge', 'ock-badge--' + (props.tone || 'neutral'), props.pill ? 'ock-badge--pill' : '', props.className) },
      props.dot ? h('span', { className: 'ock-badge__dot', style: { background: 'currentColor' } }) : null,
      props.children
    );
  }

  var STATUS_SOURCES = {
    project: { map: U.PROJECT_STATUS, tone: U.STATUS_TONE },
    evidence: { map: U.REVIEW_STATUS, tone: U.REVIEW_TONE },
    job: { map: U.JOB_STATUS, tone: U.JOB_TONE },
    document: { map: U.DOC_STATUS, tone: U.DOC_TONE },
    calculation: { map: U.CALC_STATUS, tone: U.CALC_TONE },
    validation: { map: U.VALIDATION_STATUS, tone: U.VALIDATION_TONE },
    report: { map: U.REPORT_STATUS, tone: U.REPORT_TONE },
    member: { map: U.MEMBER_STATUS, tone: U.MEMBER_TONE },
    license: { map: U.LICENSE_STATUS, tone: U.LICENSE_TONE },
    subscription: { map: U.SUBSCRIPTION_STATUS, tone: U.SUBSCRIPTION_TONE }
  };

  function StatusPill(props) {
    var source = STATUS_SOURCES[props.kind] || { map: {}, tone: {} };
    var value = props.status;
    var label = props.label || (source.map[value] || value || '—');
    var tone = props.tone || source.tone[value] || 'neutral';
    return h(Badge, { tone: tone, pill: true, dot: true, className: props.className }, label);
  }

  function Spinner(props) {
    return h('span', { className: classNames('spinner', props.large ? 'spinner--lg' : '', props.className), 'aria-hidden': 'true' });
  }

  function LoadingBlock(props) {
    return h(
      'div',
      { className: 'loading-block', role: 'status', 'aria-live': 'polite' },
      h(Spinner, null),
      h('span', null, props.label || 'Загрузка данных…')
    );
  }

  function SkeletonRows(props) {
    var count = props.count || 4;
    var rows = [];
    for (var i = 0; i < count; i += 1) {
      rows.push(
        h(
          'div',
          { key: i, className: 'skeleton', style: { width: (60 + ((i * 13) % 35)) + '%', height: 14 } },
          null
        )
      );
    }
    return h('div', { className: 'skeleton-rows', 'aria-hidden': 'true' }, rows);
  }

  function EmptyState(props) {
    return h(
      'div',
      { className: 'empty-state' },
      h('span', { className: 'empty-state__icon', 'aria-hidden': 'true' }, h(Icon, { name: props.icon || 'inbox', size: 22 })),
      props.title ? h('p', { className: 'empty-state__title' }, props.title) : null,
      props.text ? h('p', { className: 'empty-state__text' }, props.text) : null,
      props.action ? h('div', { className: 'row', style: { marginTop: 6 } }, props.action) : null
    );
  }

  function ProgressBar(props) {
    var value = Math.max(0, Math.min(100, Number(props.value) || 0));
    return h(
      'div',
      { className: 'ock-progress', style: props.style },
      props.label || props.showValue !== false
        ? h(
            'div',
            { className: 'ock-progress__top' },
            props.label ? h('span', { className: 'ock-progress__label' }, props.label) : h('span', null, ''),
            props.showValue === false ? null : h('span', { className: 'ock-progress__pct' }, Math.round(value) + '%')
          )
        : null,
      h(
        'div',
        { className: 'ock-progress__track', role: 'progressbar', 'aria-valuenow': Math.round(value), 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-label': props.ariaLabel || props.label || 'Прогресс' },
        h('div', { className: classNames('ock-progress__fill', props.tone === 'brand' ? 'ock-progress__fill--brand' : props.tone === 'warning' ? 'ock-progress__fill--warning' : ''), style: { width: value + '%' } })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Banners & problem details                                          */
  /* ------------------------------------------------------------------ */

  var TONE_ICON = { error: 'circle-alert', warning: 'triangle-alert', success: 'circle-check', info: 'info' };

  function Banner(props) {
    var tone = props.tone || 'info';
    return h(
      'div',
      { className: 'banner banner--' + tone, role: tone === 'error' ? 'alert' : 'status' },
      h('span', { className: 'banner__icon', 'aria-hidden': 'true' }, h(Icon, { name: props.icon || TONE_ICON[tone] || 'info', size: 18 })),
      h(
        'div',
        { className: 'banner__main' },
        props.title ? h('div', { className: 'banner__title' }, props.title) : null,
        props.children ? h('div', { className: 'banner__detail' }, props.children) : null,
        props.actions ? h('div', { className: 'banner__actions' }, props.actions) : null,
        props.traceId ? h('div', { className: 'banner__trace' }, 'trace_id: ' + props.traceId) : null
      ),
      props.onDismiss
        ? h(
            IconButton,
            { 'aria-label': 'Скрыть сообщение', size: 'sm', onClick: props.onDismiss },
            h(Icon, { name: 'x', size: 16 })
          )
        : null
    );
  }

  function ProblemBanner(props) {
    var error = props.error;
    if (!error) return null;
    var message = API.errorText(error);
    var actions = props.actions || [];
    if (props.onRetry) {
      actions = actions.concat([
        h(Button, { key: 'retry', variant: 'secondary', size: 'sm', iconLeft: h(Icon, { name: 'refresh-cw', size: 15 }), onClick: props.onRetry }, 'Повторить')
      ]);
    }
    if (props.onReload) {
      actions = actions.concat([
        h(Button, { key: 'reload', variant: 'secondary', size: 'sm', iconLeft: h(Icon, { name: 'rotate-ccw', size: 15 }), onClick: props.onReload }, 'Перечитать данные')
      ]);
    }
    var details = [];
    if (error.fieldErrors && error.fieldErrors.length) {
      details.push('Полей с ошибками: ' + error.fieldErrors.length);
    }
    return h(
      Banner,
      {
        tone: 'error',
        title: props.title || message,
        traceId: error.traceId || '',
        actions: actions.length ? actions : null,
        onDismiss: props.onDismiss
      },
      props.description != null ? props.description : details.length ? details.join('. ') : null
    );
  }

  function TraceText(props) {
    var [copied, setCopied] = React.useState(false);
    if (!props.id) return null;
    var copy = function () {
      try {
        navigator.clipboard.writeText(String(props.id)).then(function () {
          setCopied(true);
          window.setTimeout(function () { setCopied(false); }, 1800);
        }, function () { setCopied(false); });
      } catch (error) {
        setCopied(false);
      }
    };
    return h(
      'span',
      { className: 'row', style: { gap: 8 } },
      h('span', { className: 'banner__trace' }, 'trace_id: ' + props.id),
      h('button', { type: 'button', className: 'ock-btn ock-btn--link', onClick: copy, 'aria-label': 'Скопировать trace_id' }, copied ? 'Скопировано' : 'Копировать')
    );
  }

  /* ------------------------------------------------------------------ */
  /* Form controls                                                      */
  /* ------------------------------------------------------------------ */

  function useAutoId(prefix) {
    var id = React.useId ? React.useId() : null;
    return id ? prefix + '-' + String(id).replace(/[^a-zA-Z0-9_-]/g, '') : prefix + '-' + Math.random().toString(36).slice(2, 8);
  }

  function Input(props) {
    var generatedId = useAutoId('in');
    var id = props.id || generatedId;
    var errorId = id + '-error';
    var hintId = id + '-hint';
    var rest = Object.assign({}, props);
    ['label', 'hint', 'error', 'required', 'prefix', 'suffix', 'className', 'fieldClassName'].forEach(function (key) { delete rest[key]; });
    var describedBy = [];
    if (props.error) describedBy.push(errorId);
    if (props.hint) describedBy.push(hintId);
    return h(
      'div',
      { className: 'ock-field' },
      props.label
        ? h(
            'label',
            { className: 'ock-field__label', htmlFor: id },
            props.label,
            props.required ? h('span', { className: 'ock-field__req', 'aria-hidden': 'true' }, '*') : null
          )
        : null,
      h(
        'div',
        { className: classNames('ock-input', props.error ? 'ock-input--error' : '', props.disabled ? 'ock-input--disabled' : '', props.fieldClassName) },
        props.prefix ? h('span', { className: 'ock-input__affix', 'aria-hidden': 'true' }, props.prefix) : null,
        h(
          'input',
          Object.assign({}, rest, {
            id: id,
            className: classNames('ock-input__el', props.className),
            'aria-invalid': props.error ? 'true' : undefined,
            'aria-describedby': describedBy.length ? describedBy.join(' ') : undefined
          })
        ),
        props.suffix ? h('span', { className: 'ock-input__affix' }, props.suffix) : null
      ),
      props.error
        ? h('span', { className: 'ock-field__error', id: errorId, role: 'alert' }, props.error)
        : props.hint
          ? h('span', { className: 'ock-field__hint', id: hintId }, props.hint)
          : null
    );
  }

  function Textarea(props) {
    var generatedId = useAutoId('ta');
    var id = props.id || generatedId;
    var errorId = id + '-error';
    var hintId = id + '-hint';
    var rest = Object.assign({}, props);
    ['label', 'hint', 'error', 'required', 'className'].forEach(function (key) { delete rest[key]; });
    var describedBy = [];
    if (props.error) describedBy.push(errorId);
    if (props.hint) describedBy.push(hintId);
    var rows = props.rows || 4;
    return h(
      'div',
      { className: 'ock-field' },
      props.label
        ? h('label', { className: 'ock-field__label', htmlFor: id }, props.label, props.required ? h('span', { className: 'ock-field__req', 'aria-hidden': 'true' }, '*') : null)
        : null,
      h(
        'textarea',
        Object.assign({}, rest, {
          id: id,
          rows: rows,
          className: classNames('ock-input__el', props.className),
          style: Object.assign(
            {
              minHeight: 38,
              padding: '10px 12px',
              background: 'var(--surface-card)',
              border: '1px solid ' + (props.error ? 'var(--danger)' : 'var(--border-default)'),
              borderRadius: 'var(--radius-md)',
              fontFamily: 'var(--font-sans)',
              fontSize: 'var(--text-base)',
              color: 'var(--text-strong)',
              resize: 'vertical',
              width: '100%',
              boxSizing: 'border-box'
            },
            props.style || {}
          ),
          'aria-invalid': props.error ? 'true' : undefined,
          'aria-describedby': describedBy.length ? describedBy.join(' ') : undefined
        })
      ),
      props.error
        ? h('span', { className: 'ock-field__error', id: errorId, role: 'alert' }, props.error)
        : props.hint
          ? h('span', { className: 'ock-field__hint', id: hintId }, props.hint)
          : null
    );
  }

  function Select(props) {
    var generatedId = useAutoId('sel');
    var id = props.id || generatedId;
    var errorId = id + '-error';
    var hintId = id + '-hint';
    var rest = Object.assign({}, props);
    ['label', 'hint', 'error', 'required', 'options', 'placeholder', 'className', 'children'].forEach(function (key) { delete rest[key]; });
    var describedBy = [];
    if (props.error) describedBy.push(errorId);
    if (props.hint) describedBy.push(hintId);
    var options = props.options || [];
    return h(
      'div',
      { className: 'ock-field' },
      props.label
        ? h('label', { className: 'ock-field__label', htmlFor: id }, props.label, props.required ? h('span', { className: 'ock-field__req', 'aria-hidden': 'true' }, '*') : null)
        : null,
      h(
        'div',
        { className: classNames('ock-select', props.className) },
        h(
          'select',
          Object.assign({}, rest, {
            id: id,
            className: 'ock-select__el',
            'aria-invalid': props.error ? 'true' : undefined,
            'aria-describedby': describedBy.length ? describedBy.join(' ') : undefined
          }),
          props.placeholder ? h('option', { value: '' }, props.placeholder) : null,
          props.children
            ? props.children
            : options.map(function (option) {
                return h('option', { key: String(option.value), value: option.value, disabled: option.disabled }, option.label);
              })
        ),
        h('span', { className: 'ock-select__chev', 'aria-hidden': 'true' }, h(Icon, { name: 'chevron-down', size: 16 }))
      ),
      props.error
        ? h('span', { className: 'ock-field__error', id: errorId, role: 'alert' }, props.error)
        : props.hint
          ? h('span', { className: 'ock-field__hint', id: hintId }, props.hint)
          : null
    );
  }

  function Checkbox(props) {
    var rest = Object.assign({}, props);
    delete rest.label;
    delete rest.className;
    return h(
      'label',
      { className: classNames('ock-check', props.className), 'data-disabled': props.disabled ? 'true' : 'false' },
      h('input', Object.assign({ type: props.type || 'checkbox' }, rest)),
      h(
        'span',
        { className: 'ock-check__box', 'aria-hidden': 'true' },
        props.type === 'radio' ? h('span', { className: 'ock-check__dot' }) : h(Icon, { name: 'check', size: 13, strokeWidth: 3 })
      ),
      props.label ? h('span', { className: 'ock-check__label' }, props.label) : null
    );
  }

  function FieldGroup(props) {
    return h(
      'fieldset',
      { className: 'ock-field', style: { border: 'none', padding: 0, margin: 0, gap: 8 } },
      h('legend', { className: 'ock-field__label', style: { padding: 0 } }, props.label),
      props.children,
      props.hint ? h('span', { className: 'ock-field__hint' }, props.hint) : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Table                                                              */
  /* ------------------------------------------------------------------ */

  function Table(props) {
    var columns = props.columns || [];
    var rows = props.rows || [];
    var loading = props.loading;
    var empty = props.empty;
    return h(
      'div',
      { className: 'ock-table-wrap', 'aria-busy': loading ? 'true' : 'false' },
      h(
        'table',
        { className: classNames('ock-table', props.numeric ? 'ock-table--num' : '') },
        props.caption ? h('caption', { className: 'visually-hidden' }, props.caption) : null,
        h(
          'thead',
          null,
          h(
            'tr',
            null,
            columns.map(function (column) {
              return h(
                'th',
                { key: column.key, scope: 'col', style: { textAlign: column.align || 'left', width: column.width } },
                column.header
              );
            })
          )
        ),
        h(
          'tbody',
          null,
          rows.length
            ? rows.map(function (row, index) {
                var key = props.getRowKey ? props.getRowKey(row, index) : row.id || index;
                return h(
                  'tr',
                  {
                    key: key,
                    onClick: props.onRowClick ? function () { props.onRowClick(row, index); } : undefined,
                    style: props.onRowClick ? { cursor: 'pointer' } : undefined,
                    tabIndex: props.onRowClick ? 0 : undefined,
                    onKeyDown: props.onRowClick
                      ? function (event) {
                          if (event.key === 'Enter' || event.key === ' ') {
                            event.preventDefault();
                            props.onRowClick(row, index);
                          }
                        }
                      : undefined
                  },
                  columns.map(function (column) {
                    return h('td', { key: column.key, style: { textAlign: column.align || 'left' } }, column.render ? column.render(row, index) : row[column.key]);
                  })
                );
              })
            : h(
                'tr',
                null,
                h(
                  'td',
                  { colSpan: columns.length || 1 },
                  loading ? h(LoadingBlock, { label: props.loadingLabel || 'Загрузка…' }) : empty || h(EmptyState, { title: 'Нет данных', text: 'Список пока пуст.' })
                )
              )
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Tabs                                                               */
  /* ------------------------------------------------------------------ */

  function Tabs(props) {
    var items = props.items || [];
    return h(
      'div',
      { className: classNames('section-tabs', props.className), role: 'tablist', 'aria-label': props.label || 'Разделы' },
      items.map(function (item) {
        var active = item.value === props.value;
        return h(
          'button',
          {
            key: item.value,
            type: 'button',
            role: 'tab',
            'aria-selected': active ? 'true' : 'false',
            className: classNames('section-tabs__item', active ? 'section-tabs__item--active' : ''),
            onClick: function () { if (props.onChange && !item.disabled) props.onChange(item.value); },
            disabled: item.disabled
          },
          item.label,
          item.count != null ? h('span', { className: 'section-tabs__count' }, item.count) : null
        );
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Modal & confirm                                                    */
  /* ------------------------------------------------------------------ */

  function Modal(props) {
    var open = props.open;
    var panelRef = React.useRef(null);
    var previousFocus = React.useRef(null);

    React.useEffect(function () {
      if (!open) return undefined;
      previousFocus.current = document.activeElement;
      var previousOverflow = document.body.style.overflow;
      document.body.style.overflow = 'hidden';
      var handleKey = function (event) {
        if (event.key === 'Escape' && !props.busy) {
          event.stopPropagation();
          if (props.onClose) props.onClose();
        }
        if (event.key !== 'Tab' || !panelRef.current) return;
        var focusables = panelRef.current.querySelectorAll(
          'a[href], button:not([disabled]), textarea, input, select, [tabindex]:not([tabindex="-1"])'
        );
        if (!focusables.length) return;
        var first = focusables[0];
        var last = focusables[focusables.length - 1];
        if (event.shiftKey && document.activeElement === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
          event.preventDefault();
          first.focus();
        }
      };
      document.addEventListener('keydown', handleKey, true);
      window.setTimeout(function () {
        if (panelRef.current) {
          var target = panelRef.current.querySelector('[data-autofocus="true"]') || panelRef.current;
          if (target && target.focus) target.focus();
        }
      }, 30);
      return function () {
        document.removeEventListener('keydown', handleKey, true);
        document.body.style.overflow = previousOverflow;
        if (previousFocus.current && previousFocus.current.focus) previousFocus.current.focus();
      };
    }, [open, props.busy]);

    if (!open) return null;
    var titleId = 'modal-title-' + Math.random().toString(36).slice(2, 8);
    return ReactDOM.createPortal(
      h(
        'div',
        {
          className: 'ock-modal-backdrop',
          onMouseDown: function (event) {
            if (event.target === event.currentTarget && !props.busy && props.onClose) props.onClose();
          }
        },
        h(
          'div',
          {
            ref: panelRef,
            className: classNames('ock-modal-panel', 'ock-modal-panel--' + (props.size || 'md')),
            role: 'dialog',
            'aria-modal': 'true',
            'aria-labelledby': titleId,
            tabIndex: -1
          },
          h(
            'div',
            { className: 'ock-modal-panel__head' },
            h(
              'div',
              null,
              h('h2', { className: 'ock-modal-panel__title', id: titleId }, props.title),
              props.subtitle ? h('p', { className: 'ock-modal-panel__subtitle' }, props.subtitle) : null
            ),
            props.onClose ? h(IconButton, { 'aria-label': 'Закрыть', onClick: props.busy ? undefined : props.onClose, disabled: props.busy }, h(Icon, { name: 'x', size: 18 })) : null
          ),
          h('div', { className: 'ock-modal-panel__body' }, props.children),
          props.footer ? h('div', { className: 'ock-modal-panel__foot' }, props.footer) : null
        )
      ),
      document.body
    );
  }

  function ConfirmDialog(props) {
    return h(
      Modal,
      {
        open: !!props.open,
        title: props.title,
        subtitle: props.subtitle,
        size: 'sm',
        onClose: props.busy ? undefined : props.onCancel,
        footer: h(
          React.Fragment,
          null,
          h(Button, { variant: 'secondary', onClick: props.onCancel, disabled: props.busy }, props.cancelLabel || 'Отмена'),
          h(
            Button,
            {
              variant: props.tone === 'danger' ? 'danger' : 'primary',
              onClick: props.onConfirm,
              loading: props.busy,
              'data-autofocus': 'true'
            },
            props.confirmLabel || 'Подтвердить'
          )
        )
      },
      props.children || h('p', { className: 'banner__detail', style: { margin: 0 } }, props.message)
    );
  }

  /* ------------------------------------------------------------------ */
  /* Toasts                                                             */
  /* ------------------------------------------------------------------ */

  function Toasts() {
    var items = window.Toast.useToasts();
    if (!items.length) return null;
    return h(
      'div',
      { className: 'toast-stack', role: 'status', 'aria-live': 'polite' },
      items.map(function (item) {
        return h(
          'div',
          { key: item.id, className: classNames('toast', item.tone !== 'default' ? 'toast--' + item.tone : '') },
          h('span', { style: { display: 'inline-flex', marginTop: 2 }, 'aria-hidden': 'true' }, h(Icon, { name: item.tone === 'danger' ? 'circle-alert' : item.tone === 'success' ? 'circle-check' : 'info', size: 17 })),
          h(
            'div',
            { className: 'toast__body' },
            h('div', null, item.message),
            item.traceId ? h('div', { className: 'small', style: { opacity: 0.75, fontFamily: 'var(--font-mono)' } }, 'trace_id: ' + item.traceId) : null
          ),
          h(
            'button',
            { type: 'button', className: 'toast__close', 'aria-label': 'Закрыть уведомление', onClick: function () { window.Toast.dismiss(item.id); } },
            h(Icon, { name: 'x', size: 15 })
          )
        );
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Content helpers                                                    */
  /* ------------------------------------------------------------------ */

  function Highlight(props) {
    var text = String(props.text == null ? '' : props.text);
    var fragment = String(props.fragment == null ? '' : props.fragment);
    if (!text) return null;
    if (!fragment) return text;
    var index = text.toLowerCase().indexOf(fragment.toLowerCase());
    if (index === -1) return text;
    return h(
      React.Fragment,
      null,
      text.slice(0, index),
      h('mark', { className: 'highlight' }, text.slice(index, index + fragment.length)),
      text.slice(index + fragment.length)
    );
  }

  function DetailList(props) {
    var items = (props.items || []).filter(function (item) { return item; });
    if (!items.length) return props.empty || null;
    return h(
      'dl',
      { className: 'kv' },
      items.map(function (item, index) {
        return h(
          React.Fragment,
          { key: item.label + '-' + index },
          h('dt', null, item.label),
          h('dd', { className: item.mono ? 'mono' : undefined }, item.value == null || item.value === '' ? '—' : item.value)
        );
      })
    );
  }

  function CopyInline(props) {
    var [copied, setCopied] = React.useState(false);
    var copy = function () {
      try {
        navigator.clipboard.writeText(String(props.value)).then(function () {
          setCopied(true);
          window.setTimeout(function () { setCopied(false); }, 1500);
        }, function () { setCopied(false); });
      } catch (error) {
        setCopied(false);
      }
    };
    return h(
      'button',
      { type: 'button', className: 'ock-btn ock-btn--link small', onClick: copy, title: props.title || 'Скопировать' },
      copied ? 'Скопировано' : props.children || 'Копировать'
    );
  }

  function InlineLoader(props) {
    return h(
      'span',
      { className: 'row', style: { gap: 8, color: 'var(--text-muted)', fontSize: 'var(--text-sm)' }, role: 'status' },
      h(Spinner, null),
      h('span', null, props.label || 'Загрузка…')
    );
  }

  window.P = {
    Icon: Icon,
    Button: Button,
    IconButton: IconButton,
    Card: Card,
    Badge: Badge,
    StatusPill: StatusPill,
    Spinner: Spinner,
    LoadingBlock: LoadingBlock,
    SkeletonRows: SkeletonRows,
    EmptyState: EmptyState,
    ProgressBar: ProgressBar,
    Banner: Banner,
    ProblemBanner: ProblemBanner,
    TraceText: TraceText,
    Input: Input,
    Textarea: Textarea,
    Select: Select,
    Checkbox: Checkbox,
    FieldGroup: FieldGroup,
    Table: Table,
    Tabs: Tabs,
    Modal: Modal,
    ConfirmDialog: ConfirmDialog,
    Toasts: Toasts,
    Highlight: Highlight,
    DetailList: DetailList,
    CopyInline: CopyInline,
    InlineLoader: InlineLoader
  };
})();
