/* =====================================================================
   Профиль и настройки (legacy CORE-15 / REP-04): ФИО, реквизиты СРО,
   контакт и формат отчёта по умолчанию.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var EMPTY = {
    full_name: '',
    sro_registry: '',
    sro_number: '',
    email: '',
    phone: '',
    default_report_format: 'docx'
  };

  function ProfileScreen() {
    var state = AppStore.useAppStore();
    var [form, setForm] = React.useState(EMPTY);
    var [loading, setLoading] = React.useState(true);
    var [saving, setSaving] = React.useState(false);
    var [saved, setSaved] = React.useState(false);
    var [error, setError] = React.useState(null);

    Forms.useTitle('Профиль и настройки');

    React.useEffect(function () {
      var controller = new AbortController();
      setLoading(true);
      API.get('/me/profile', { signal: controller.signal })
        .then(function (data) {
          setForm(Object.assign({}, EMPTY, data || {}));
        })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setError(loadError);
        })
        .then(function () { if (!controller.signal.aborted) setLoading(false); });
      return function () { controller.abort(); };
    }, []);

    function update(field) {
      return function (event) {
        var next = Object.assign({}, form);
        next[field] = event && event.target ? event.target.value : event;
        setForm(next);
        setSaved(false);
      };
    }

    function save() {
      setSaving(true);
      setError(null);
      API.put('/me/profile', {
        full_name: form.full_name || '',
        sro_registry: form.sro_registry || '',
        sro_number: form.sro_number || '',
        email: form.email || '',
        phone: form.phone || '',
        default_report_format: form.default_report_format || 'docx'
      })
        .then(function (data) {
          setForm(Object.assign({}, EMPTY, data || {}));
          setSaved(true);
          if (AppStore.refreshMe) AppStore.refreshMe();
        })
        .catch(function (saveError) { setError(saveError); })
        .then(function () { setSaving(false); });
    }

    var header = h(L.PageHead, {
      title: 'Профиль и настройки',
      subtitle: 'ФИО и реквизиты СРО попадают в отчёт об оценке; формат по умолчанию используется при скачивании.',
      actions: [
        h(P.Button, { key: 'save', variant: 'primary', loading: saving, onClick: save }, 'Сохранить')
      ]
    });

    if (loading) {
      return h('div', { className: 'page' }, header,
        h('div', { className: 'card', style: { padding: 24 } }, h(P.Spinner, null)));
    }

    return h('div', { className: 'page' }, header,
      error
        ? h(P.Banner, { tone: 'danger', title: 'Не удалось сохранить настройки' },
            h('div', null, error.message || String(error)))
        : null,
      saved
        ? h(P.Banner, { tone: 'success', title: 'Настройки сохранены' },
            h('div', null, 'Профиль обновлён: изменения применятся к новым отчётам.'))
        : null,
      h('div', { className: 'card', style: { padding: 20, maxWidth: 720 } },
        h('div', { className: 'strong', style: { marginBottom: 12 } }, 'Данные исполнителя'),
        h('div', { style: { display: 'grid', gap: 14 } },
          h(P.FieldGroup, { label: 'ФИО', htmlFor: 'profile-full-name', required: true },
            h(P.Input, {
              id: 'profile-full-name',
              value: form.full_name || '',
              onChange: update('full_name'),
              placeholder: 'Иванов Иван Иванович'
            })),
          h(P.FieldGroup, { label: 'Реестр СРО', htmlFor: 'profile-sro-registry' },
            h(P.Input, {
              id: 'profile-sro-registry',
              value: form.sro_registry || '',
              onChange: update('sro_registry'),
              placeholder: 'СРО «Эксперт»'
            })),
          h(P.FieldGroup, { label: 'Номер в реестре СРО', htmlFor: 'profile-sro-number' },
            h(P.Input, {
              id: 'profile-sro-number',
              value: form.sro_number || '',
              onChange: update('sro_number'),
              placeholder: '0001234'
            })),
          h(P.FieldGroup, { label: 'E-mail', htmlFor: 'profile-email' },
            h(P.Input, {
              id: 'profile-email',
              type: 'email',
              value: form.email || '',
              onChange: update('email'),
              placeholder: 'appraiser@example.com'
            })),
          h(P.FieldGroup, { label: 'Телефон', htmlFor: 'profile-phone' },
            h(P.Input, {
              id: 'profile-phone',
              value: form.phone || '',
              onChange: update('phone'),
              placeholder: '+7 900 000-00-00'
            })),
          h(P.FieldGroup, {
            label: 'Формат отчёта по умолчанию',
            htmlFor: 'profile-format',
            hint: 'Используется кнопкой скачивания и эндпоинтом artifacts/default'
          },
            h(P.Select, {
              id: 'profile-format',
              value: form.default_report_format || 'docx',
              onChange: update('default_report_format'),
              options: [
                { value: 'docx', label: 'DOCX (Word)' },
                { value: 'pdf', label: 'PDF' }
              ]
            }))
        ),
        h('div', { style: { marginTop: 18, display: 'flex', gap: 10 } },
          h(P.Button, { variant: 'primary', loading: saving, onClick: save }, 'Сохранить'),
          h(P.Button, {
            variant: 'secondary',
            onClick: function () { window.location.hash = '#/projects'; }
          }, 'К проектам')))
    );
  }

  window.ProfileScreen = ProfileScreen;
})();
