/* =====================================================================
   Административная панель импорта объявлений ADS API.
   Данные: GET /api/v1/market/ads/overview (обновление раз в 10 секунд),
   управление: POST /api/v1/market/ads/control, POST /api/v1/market/ads/jobs.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var U = window.U;
  var API = window.API;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var IMPORT_STATUS = {
    running: 'Работает',
    paused: 'Приостановлен',
    auth_paused: 'Остановлен: ошибка API',
    offline: 'Воркер не запущен',
    unknown: 'Нет данных'
  };

  function importTone(status) {
    if (status === 'running') return 'success';
    if (status === 'paused') return 'warning';
    if (status === 'auth_paused' || status === 'offline') return 'danger';
    return 'neutral';
  }

  var JOB_STATUS = {
    queued: 'В очереди',
    running: 'Выполняется',
    done: 'Завершено',
    failed: 'Ошибка',
    cancelled: 'Отменено'
  };

  function jobTone(status) {
    if (status === 'done') return 'success';
    if (status === 'failed') return 'danger';
    if (status === 'running') return 'brand';
    if (status === 'queued') return 'info';
    return 'neutral';
  }

  var BACKFILL_STATUS = {
    running: 'Идёт полная выгрузка',
    pending: 'Ожидает продолжения',
    done: 'Полная выгрузка завершена',
    failed: 'Остановлена с ошибкой'
  };

  function backfillTone(status) {
    if (status === 'done') return 'success';
    if (status === 'failed') return 'danger';
    if (status === 'running') return 'brand';
    return 'warning';
  }

  function n(value) {
    if (value == null) return '0';
    return U.fmtNumber(value);
  }

  function pct(value) {
    if (value == null) return '—';
    return (Math.round(Number(value) * 10) / 10).toLocaleString('ru-RU') + '%';
  }

  function dayOffset(days) {
    var d = new Date();
    d.setDate(d.getDate() + days);
    return U.toIsoDate(d);
  }

  function shortDate(value) {
    if (!value) return '—';
    return U.fmtDateTime(value);
  }

  function Metric(props) {
    return h(
      'div',
      {
        style: {
          border: '1px solid var(--border-default)',
          borderRadius: 12,
          padding: '14px 16px',
          background: 'var(--surface-1, #fff)',
          minWidth: 0
        }
      },
      h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginBottom: 6 } }, props.label),
      h('div', { style: { fontSize: 24, fontWeight: 700, lineHeight: 1.15, letterSpacing: '-0.01em' } }, props.value),
      props.hint ? h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginTop: 6 } }, props.hint) : null
    );
  }

  function Section(props) {
    return h(
      P.Card,
      { title: props.title, actions: props.actions, className: props.className, style: props.style },
      props.children
    );
  }

  function ImportPanel(props) {
    var canManage = props.canManage !== false;

    var ov = Forms.useAsync(function (signal) {
      return API.get('/market/ads/overview', { signal: signal, retries: 0 });
    }, []);

    var [busy, setBusy] = React.useState('');
    var [actionError, setActionError] = React.useState(null);
    var [notice, setNotice] = React.useState('');
    var [errorFilter, setErrorFilter] = React.useState('');
    var [region, setRegion] = React.useState('');
    var [selectedCats, setSelectedCats] = React.useState([2, 3, 4, 5, 6, 7, 8]);
    var [form, setForm] = React.useState({ from: dayOffset(-7), to: dayOffset(0) });

    React.useEffect(function () {
      var timer = window.setInterval(function () { ov.reload(); }, 10000);
      return function () { window.clearInterval(timer); };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, []);

    var data = ov.data || {};
    var imp = data.import || {};
    var list = data.listings || {};
    var hist = data.historical || {};
    var bf = data.backfill || {};
    var scans = bf.scans || [];
    var queue = data.queue || {};
    var quality = data.quality || {};
    var actuality = data.actuality || {};
    var categories = data.categories || [];
    var regions = data.regions || [];
    var errors = data.errors || [];
    var jobs = data.jobs || [];
    var chart = hist.chart_7d || [];

    function control(action) {
      if (!canManage || busy) return;
      setBusy(action);
      setActionError(null);
      setNotice('');
      API.post('/market/ads/control', { action: action }, { retries: 0 })
        .then(function () {
          setNotice(action === 'pause' ? 'Импорт приостановлен.' : 'Импорт возобновлён.');
          ov.reload();
        })
        .catch(function (error) { setActionError(error); })
        .then(function () { setBusy(''); });
    }

    function submitJob(event) {
      if (event && event.preventDefault) event.preventDefault();
      if (!canManage || busy) return;
      var cats = selectedCats.slice().sort(function (a, b) { return a - b; });
      if (!cats.length) {
        setActionError({ message: 'Выберите хотя бы одну категорию для исторической загрузки.' });
        return;
      }
      if (!form.from || !form.to) {
        setActionError({ message: 'Укажите период загрузки.' });
        return;
      }
      if (form.from > form.to) {
        setActionError({ message: 'Дата начала периода должна быть не позже даты окончания.' });
        return;
      }
      setBusy('job');
      setActionError(null);
      setNotice('');
      var body = { kind: 'historical', date_from: form.from, date_to: form.to, categories: cats };
      if (region) body.region = region;
      API.post('/market/ads/jobs', body, { retries: 0 })
        .then(function (result) {
          setNotice('Задание создано: ' + (result && result.intervals_planned ? result.intervals_planned + ' интервалов' : 'в очереди') + '.');
          ov.reload();
        })
        .catch(function (error) { setActionError(error); })
        .then(function () { setBusy(''); });
    }

    function toggleCategory(id) {
      setSelectedCats(function (prev) {
        if (prev.indexOf(id) >= 0) return prev.filter(function (x) { return x !== id; });
        return prev.concat([id]);
      });
    }

    if (ov.loading) {
      return h(P.Card, null, h(P.LoadingBlock, { label: 'Загрузка статистики импорта…' }));
    }
    if (ov.error && !ov.data) {
      return h(P.ProblemBanner, { error: ov.error, title: 'Не удалось загрузить панель импорта', onRetry: ov.reload });
    }

    var filteredErrors = errors.filter(function (item) {
      if (!errorFilter.trim()) return true;
      var haystack = [item.source, item.method, item.outcome, item.message].join(' ');
      return haystack.toLowerCase().indexOf(errorFilter.trim().toLowerCase()) >= 0;
    });

    var maxChart = 1;
    chart.forEach(function (point) { if (point.rows > maxChart) maxChart = point.rows; });

    var errorColumns = [
      { key: 'ts', header: 'Время', width: 160, render: function (row) { return shortDate(row.ts); } },
      { key: 'source', header: 'Источник', width: 150 },
      { key: 'method', header: 'Метод', width: 110 },
      { key: 'outcome', header: 'Исход', width: 110 },
      { key: 'message', header: 'Сообщение', render: function (row) { return row.message || '—'; } }
    ];

    var sourceColumns = [
      {
        key: 'name',
        header: 'Источник',
        render: function (row) { return h('div', null, h('strong', null, row.name), h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, row.code + ' · source_id=' + row.source_id)); }
      },
      { key: 'listings', header: 'Объявлений', align: 'right', render: function (row) { return n(row.listings); } },
      { key: 'added_24h', header: 'За сутки', align: 'right', render: function (row) { return n(row.added_24h); } },
      { key: 'versions', header: 'Версий', align: 'right', render: function (row) { return n(row.versions); } }
    ];

    var jobColumns = [
      { key: 'kind', header: 'Тип', width: 100 },
      {
        key: 'period',
        header: 'Период',
        render: function (row) { return shortDate(row.date_from) + ' — ' + shortDate(row.date_to); }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 130,
        render: function (row) { return h(P.Badge, { tone: jobTone(row.status) }, JOB_STATUS[row.status] || row.status); }
      },
      {
        key: 'progress',
        header: 'Интервалы',
        align: 'right',
        render: function (row) { return n(row.intervals_done) + ' / ' + n(row.intervals_total) + (row.intervals_failed ? ' (ошибок: ' + row.intervals_failed + ')' : ''); }
      },
      { key: 'rows_loaded', header: 'Строк', align: 'right', render: function (row) { return n(row.rows_loaded); } },
      {
        key: 'rows',
        header: 'Новые / обновл. / пропущ.',
        align: 'right',
        render: function (row) { return n(row.rows_new) + ' / ' + n(row.rows_updated) + ' / ' + n(row.rows_skipped); }
      },
      { key: 'error', header: 'Ошибка', render: function (row) { return row.error || '—'; } }
    ];

    var scanColumns = [
      {
        key: 'category',
        header: 'Категория',
        render: function (row) { return h('div', null, h('strong', null, row.category_name || ('#' + row.category_id)), h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'category_id=' + row.category_id)); }
      },
      { key: 'region', header: 'Регион', width: 170, render: function (row) { return row.region || 'Все регионы'; } },
      {
        key: 'status',
        header: 'Статус',
        width: 130,
        render: function (row) { return h(P.Badge, { tone: backfillTone(row.status) }, JOB_STATUS[row.status] || row.status); }
      },
      { key: 'next_start_id', header: 'След. ID', align: 'right', render: function (row) { return n(row.next_start_id); } },
      { key: 'pages', header: 'Страниц', align: 'right', render: function (row) { return n(row.pages); } },
      { key: 'rows_received', header: 'Получено', align: 'right', render: function (row) { return n(row.rows_received); } },
      {
        key: 'rows',
        header: 'Новые / обновл. / пропущ.',
        align: 'right',
        render: function (row) { return n(row.rows_new) + ' / ' + n(row.rows_updated) + ' / ' + n(row.rows_skipped); }
      },
      { key: 'rows_rejected', header: 'Отклонено', align: 'right', render: function (row) { return n(row.rows_rejected); } },
      { key: 'last_error', header: 'Ошибка', render: function (row) { return row.last_error || '—'; } }
    ];

    return h(
      React.Fragment,
      null,
      h(LayoutPageHead, { title: 'Импорт объявлений', subtitle: 'ADS API (ads-api.ru): сбор, нормализация, историческая загрузка и актуальность.' }),

      actionError ? h(P.Banner, { tone: 'error', children: API.errorText ? API.errorText(actionError) : (actionError.message || 'Ошибка запроса') }) : null,
      notice ? h(P.Banner, { tone: 'success', children: notice }) : null,
      imp.status === 'auth_paused' ? h(P.Banner, { tone: 'error', title: 'Импорт остановлен из-за ошибки API', children: imp.pause_reason || 'Проверьте ADS_API_USER и ADS_API_TOKEN.' }) : null,
      imp.status === 'offline' ? h(P.Banner, { tone: 'warning', title: 'Воркер импорта не запущен', children: 'Проверьте ADS_ENABLED, ADS_API_USER и ADS_API_TOKEN в .env и перезапустите market.' }) : null,
      imp.status === 'paused' && imp.pause_reason && imp.pause_reason !== 'manual' ? h(P.Banner, { tone: 'warning', title: 'Импорт приостановлен', children: imp.pause_reason }) : null,

      h(
        'div',
        { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(190px, 1fr))', gap: 12, margin: '16px 0' } },
        h(Metric, { label: 'Объявлений в базе', value: n(list.total), hint: 'версий: ' + n(list.versions_total) }),
        h(Metric, { label: 'Добавлено за сутки', value: '+' + n(list.added_24h), hint: 'новых объявлений' }),
        h(Metric, {
          label: 'Успешные запросы',
          value: imp.requests_24h ? pct(imp.success_rate_24h) : '—',
          hint: 'за 24 ч: ' + n(imp.requests_24h)
        }),
        h(Metric, {
          label: 'Интервал запросов',
          value: (imp.interval_seconds != null ? imp.interval_seconds : '—') + ' сек.',
          hint: 'минимум по тарифу — 5 сек.'
        })
      ),

      h(
        Section,
        {
          title: 'Состояние',
          actions: h(
            'div',
            { style: { display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' } },
            h('span', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'обновлено ' + shortDate(data.generated_at)),
            h(P.Button, { variant: 'secondary', onClick: ov.reload, disabled: ov.refreshing }, 'Обновить'),
            canManage
              ? h(P.Button, {
                  variant: imp.paused ? 'primary' : 'secondary',
                  onClick: function () { control(imp.paused ? 'start' : 'pause'); },
                  disabled: !!busy
                }, imp.paused ? (busy ? 'Запуск…' : 'Запустить импорт') : (busy ? 'Пауза…' : 'Приостановить импорт'))
              : null
          )
        },
        h(
          'div',
          { style: { display: 'flex', flexWrap: 'wrap', gap: 20, alignItems: 'center' } },
          h('div', { className: 'row', style: { gap: 8 } }, h(P.Icon, { name: 'database', size: 18 }), h('span', null, 'Сбор объявлений'), h(P.Badge, { tone: importTone(imp.status), pill: true, dot: true }, IMPORT_STATUS[imp.status] || imp.status || '—')),
          h('div', { className: 'row', style: { gap: 8 } }, h(P.Icon, { name: 'list-checks', size: 18 }), h('span', null, 'Нормализация данных'), h(P.Badge, { tone: data.normalization_active ? 'success' : 'neutral', pill: true, dot: true }, data.normalization_active ? 'Активна' : 'Ожидает')),
          h('div', { className: 'row', style: { gap: 8 } }, h(P.Icon, { name: 'server', size: 18 }), h('span', null, 'База данных'), h(P.Badge, { tone: data.database_available ? 'success' : 'danger', pill: true, dot: true }, data.database_available ? 'Доступна' : 'Недоступна')),
          h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Последний успешный запрос: ' + shortDate(imp.last_success_at))
        )
      ),

      bf.enabled
        ? h(
            Section,
            { title: 'Полная выгрузка всех объявлений (startid)' },
            h(
              'div',
              { className: 'row', style: { gap: 10, flexWrap: 'wrap', alignItems: 'center', marginBottom: 10 } },
              h(P.Badge, { tone: backfillTone(bf.status), pill: true, dot: true }, BACKFILL_STATUS[bf.status] || bf.status || '—'),
              h('span', { style: { color: 'var(--text-muted)', fontSize: 12 } },
                'Категорий завершено: ' + n(bf.categories_done) + ' / ' + n(bf.categories_total) +
                (bf.categories_failed ? ' · ошибок: ' + n(bf.categories_failed) : '')),
              bf.current_category_id
                ? h('span', { style: { color: 'var(--text-muted)', fontSize: 12 } },
                    'Сейчас: ' + (bf.current_region ? bf.current_region + ' · ' : '') +
                    (bf.current_category_name || ('#' + bf.current_category_id)) +
                    ' · ID ' + n(bf.next_start_id) + (bf.upper_id ? ' / ~' + n(bf.upper_id) : ''))
                : null
            ),
            h(P.ProgressBar, { value: bf.progress_percent || 0, label: bf.expected_rows ? 'Прогресс по объёму строк (оценка)' : 'Прогресс по ID (оценка)' }),
            h(
              'div',
              { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(130px, 1fr))', gap: 10, margin: '12px 0' } },
              bf.expected_rows ? h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Ожидается строк'), h('strong', null, '~' + n(bf.expected_rows))) : null,
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Страниц'), h('strong', null, n(bf.pages))),
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Получено строк'), h('strong', null, n(bf.rows_received))),
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Новые'), h('strong', null, n(bf.rows_new))),
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Обновлённые'), h('strong', null, n(bf.rows_updated))),
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Пропущенные'), h('strong', null, n(bf.rows_skipped))),
              h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Отклонённые'), h('strong', null, n(bf.rows_rejected)))
            ),
            h(P.Table, {
              columns: scanColumns,
              rows: scans,
              numeric: false,
              getRowKey: function (row) { return row.category_id; },
              empty: h(P.EmptyState, { icon: 'history', title: 'Полная выгрузка не настроена', text: 'Включите ADS_BACKFILL_ENABLED и перезапустите market.' })
            }),
            h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginTop: 8 } },
              'Идёт в свободных слотах rate limiter, уступая инкрементальной загрузке и проверке актуальности. ' +
              'Категория завершается, когда API возвращает меньше 1000 строк; граничные объявления с несколькими версиями перечитываются идемпотентно.')
          )
        : null,

      h(
        'div',
        { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 16, marginTop: 16 } },
        h(
          Section,
          { title: 'Историческая загрузка' },
          hist.job_id
            ? h(
                React.Fragment,
                null,
                h('div', { style: { display: 'flex', justifyContent: 'space-between', gap: 12, marginBottom: 10, flexWrap: 'wrap' } },
                  h('span', null, 'Задание ' + U.shortId(hist.job_id) + ' · ' + shortDate(hist.date_from) + ' — ' + shortDate(hist.date_to)),
                  h(P.Badge, { tone: jobTone(hist.status) }, JOB_STATUS[hist.status] || hist.status || '—')
                ),
                h(P.ProgressBar, { value: hist.processed_percent || 0, label: 'Обработано интервалов' }),
                h(
                  'div',
                  { style: { display: 'grid', gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', gap: 10, marginTop: 12 } },
                  h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Всего'), h('strong', null, n(hist.intervals_total))),
                  h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Готово'), h('strong', null, n(hist.intervals_done))),
                  h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'В очереди'), h('strong', null, n(hist.intervals_pending))),
                  h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Ошибок'), h('strong', null, n(hist.intervals_failed)))
                ),
                h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginTop: 10 } },
                  'Загружено строк: ' + n(hist.rows_loaded) + ' · новые: ' + n(hist.rows_new) + ' · обновлённые: ' + n(hist.rows_updated) + ' · пропущенные: ' + n(hist.rows_skipped))
              )
            : h(P.EmptyState, { icon: 'history', title: 'Историческая загрузка не запускалась', text: 'Выберите категории, регион и период ниже и запустите загрузку.' }),
          h('div', { style: { marginTop: 14 } },
            h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginBottom: 6 } }, 'Загружено версий за 7 дней'),
            h(
              'div',
              { style: { display: 'flex', alignItems: 'flex-end', gap: 8, height: 96 }, role: 'img', 'aria-label': 'График загрузки за 7 дней' },
              chart.map(function (point) {
                var height = Math.max(4, Math.round((point.rows / maxChart) * 80));
                return h(
                  'div',
                  { key: point.date, style: { flex: 1, minWidth: 0, textAlign: 'center' }, title: point.date + ': ' + n(point.rows) },
                  h('div', { style: { fontSize: 10, color: 'var(--text-muted)', marginBottom: 2 } }, point.rows ? n(point.rows) : ''),
                  h('div', { style: { height: height, background: point.rows ? 'var(--blue-500, #2f6fed)' : 'var(--neutral-200, #e5e7eb)', borderRadius: '4px 4px 0 0' } }),
                  h('div', { style: { fontSize: 10, color: 'var(--text-muted)', marginTop: 4 } }, String(point.date).slice(5))
                );
              })
            )
          )
        ),
        h(
          Section,
          { title: 'Выбор параметров загрузки' },
          canManage
            ? h(
                'form',
                { onSubmit: submitJob },
                h(
                  'div',
                  { style: { display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: 12 } },
                  h(P.Input, {
                    id: 'ads-date-from', type: 'date', label: 'Дата с', required: true,
                    value: form.from, onChange: function (e) { setForm(Object.assign({}, form, { from: e.target.value })); }
                  }),
                  h(P.Input, {
                    id: 'ads-date-to', type: 'date', label: 'Дата по (включительно)', required: true,
                    value: form.to, onChange: function (e) { setForm(Object.assign({}, form, { to: e.target.value })); }
                  })
                ),
                h('div', { style: { marginTop: 12 } },
                  h(P.Select, {
                    id: 'ads-region', label: 'Регион (фильтр city, необязательно)',
                    value: region, onChange: function (e) { setRegion(e.target.value); },
                    options: [{ value: '', label: 'Все регионы' }].concat(regions.map(function (r) { return { value: r, label: r }; }))
                  }),
                  regions.length === 0 ? h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginTop: 4 } }, 'Список регионов появится после первой загрузки объявлений.') : null
                ),
                h(P.FieldGroup, { label: 'Категории' },
                  h(
                    'div',
                    { style: { display: 'flex', flexWrap: 'wrap', gap: '8px 16px', marginTop: 4 } },
                    categories.map(function (cat) {
                      return h(P.Checkbox, {
                        key: cat.category_id,
                        label: cat.name + ' (' + cat.category_id + ')',
                        checked: selectedCats.indexOf(cat.category_id) >= 0,
                        onChange: function () { toggleCategory(cat.category_id); }
                      });
                    })
                  )
                ),
                h('div', { className: 'row', style: { gap: 10, marginTop: 12, flexWrap: 'wrap' } },
                  h(P.Button, { type: 'submit', variant: 'primary', disabled: !!busy }, busy === 'job' ? 'Создание задания…' : 'Запустить историческую загрузку'),
                  h('span', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Один запрос — не чаще раза в ' + (imp.interval_seconds || 6) + ' сек.; 1000 записей на ответ.')
                )
              )
            : h('div', { style: { color: 'var(--text-muted)' } }, 'Управление импортом доступно администратору с правом market.import.')
        )
      ),

      h(
        Section,
        { title: 'Очередь и задания', style: { marginTop: 16 } },
        h(
          'div',
          { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(120px, 1fr))', gap: 10, marginBottom: 14 } },
          h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Ожидают'), h('strong', null, n(queue.pending))),
          h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'В работе'), h('strong', null, n(queue.running))),
          h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Ошибки'), h('strong', null, n(queue.failed))),
          h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Неполные'), h('strong', null, n(queue.incomplete))),
          h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Завершено'), h('strong', null, n(queue.done)))
        ),
        h(P.Table, {
          columns: jobColumns, rows: jobs.slice(0, 10), numeric: false, getRowKey: function (row) { return row.id; },
          empty: h(P.EmptyState, { icon: 'history', title: 'Заданий пока нет', text: 'Запустите историческую загрузку или дождитесь автоматического инкрементального задания.' })
        })
      ),

      h(
        'div',
        { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 16, marginTop: 16 } },
        h(
          Section,
          { title: 'Статистика по источникам' },
          h(P.Table, {
            columns: sourceColumns, rows: list.by_source || [], numeric: false,
            getRowKey: function (row) { return row.source_id; },
            empty: h(P.EmptyState, { icon: 'building-2', title: 'Источников нет', text: 'Данные появятся после первого импорта.' })
          })
        ),
        h(
          Section,
          { title: 'Качество данных и актуальность' },
          h(
            'div',
            { style: { display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(130px, 1fr))', gap: 10 } },
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Версий'), h('strong', null, n(quality.versions_total))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Без цены'), h('strong', null, n(quality.missing_price))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Без площади'), h('strong', null, n(quality.missing_area))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Без координат'), h('strong', null, n(quality.missing_coords))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Аномалии'), h('strong', null, n(quality.anomalies))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Неизвестная сделка'), h('strong', null, n(quality.unknown_deal))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Низкое качество'), h('strong', null, n(quality.low_quality))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Кандидаты в дубли'), h('strong', null, n(quality.duplicate_candidates))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Проверено'), h('strong', null, n(actuality.checked))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Актуальны'), h('strong', null, n(actuality.actual))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Сняты'), h('strong', null, n(actuality.inactive))),
            h('div', null, h('div', { style: { color: 'var(--text-muted)', fontSize: 12 } }, 'Не проверялись'), h('strong', null, n(actuality.unchecked)))
          ),
          h('div', { style: { color: 'var(--text-muted)', fontSize: 12, marginTop: 10 } },
            'Цены — предложения продавцов, а не подтверждённые сделки. Отсутствие результата проверки не означает снятие объявления.')
        )
      ),

      h(
        Section,
        { title: 'Ошибки импорта', style: { marginTop: 16 }, actions: h('div', { style: { width: 260 } }, h(P.Input, {
          id: 'ads-error-filter', label: 'Фильтр по ошибкам', placeholder: 'например, network или 429',
          value: errorFilter, onChange: function (e) { setErrorFilter(e.target.value); }
        })) },
        h(P.Table, {
          columns: errorColumns, rows: filteredErrors.slice(0, 50), numeric: false,
          getRowKey: function (row, index) { return row.ts + ':' + index; },
          empty: h(P.EmptyState, { icon: 'circle-check', title: errorFilter ? 'Ошибок по фильтру нет' : 'Ошибок нет', text: 'Журнал запросов и интервалов пуст.' })
        })
      )
    );
  }

  // Используем Layout.PageHead, если он доступен (панель встроена в AdminScreen).
  function LayoutPageHead(props) {
    if (window.Layout && window.Layout.PageHead) return h(window.Layout.PageHead, props);
    return h('div', { style: { marginBottom: 12 } }, h('h2', { style: { margin: 0 } }, props.title), h('div', { style: { color: 'var(--text-muted)' } }, props.subtitle));
  }

  window.ImportPanel = ImportPanel;
})();
