/* =====================================================================
   Онбординг (legacy CORE-16 / INT-06): короткий тур по платформе.
   Показывается один раз (localStorage), открывается заново из меню.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var KEY = 'ocenka.onboarding.v1';

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var STEPS = [
    {
      title: 'Проекты оценки',
      text: 'Каждая заявка — проект: код, объект, заказчик и этап. Список фильтруется по названию, коду и этапу.'
    },
    {
      title: 'Карточка проекта',
      text: 'Слева — шаги оценки: документы, факты, аналоги, расчёт, проверка, отчёты. Готовность и стоимость видны сразу на «Обзоре».'
    },
    {
      title: 'Документы проекта',
      text: 'Загрузите PDF/DOCX/XLSX: сервис проверит тип и контрольную сумму, извлечёт текст для фактов.'
    },
    {
      title: 'Факты и аналоги',
      text: 'Факты и аналоги утверждает оценщик — он один проходит весь цикл проекта; аналоги фиксируют снимок цены, адреса и даты наблюдения. Без этого расчёт не запустится.'
    },
    {
      title: 'Расчёт',
      text: 'Выберите методику (сравнительный, доходный, затратный, комбинированный), запустите и утвердите результат — он попадёт в отчёт.'
    },
    {
      title: 'Проверка и отчёт',
      text: 'Проверка ищет расхождения в числах; предупреждения требуют явного подтверждения. После финализации доступны DOCX, PDF и XLSX.'
    },
    {
      title: 'Доска проектов',
      text: 'Шесть этапов на одном экране: видно, что в черновике, что на проверке, что в расчёте и что завершено.'
    },
    {
      title: 'Аналитика рынка',
      text: 'Медианы и средние, срезы по стенам/состоянию/эпохе, ценовые и площадные диапазоны, динамика по месяцам, экспорт CSV.'
    },
    {
      title: 'Профиль и формат отчёта',
      text: 'ФИО, СРО и формат отчёта по умолчанию задаются в профиле — они попадают в подпись DOCX и в выдачу артефактов.'
    },
    {
      title: 'Подсказки на каждом экране',
      text: 'Кнопка «?» в верхней панели открывает подсказку по текущему экрану — что здесь делают и на что смотреть.'
    }
  ];
  function shouldShow() {
    try {
      return !window.localStorage.getItem(KEY);
    } catch (error) {
      return false;
    }
  }

  function markDone() {
    try {
      window.localStorage.setItem(KEY, new Date().toISOString());
    } catch (error) {
      /* localStorage может быть недоступен — тур просто покажется снова */
    }
  }

  function Tour(props) {
    var [index, setIndex] = React.useState(0);
    var step = STEPS[index];
    var last = index === STEPS.length - 1;

    function finish() {
      markDone();
      if (props.onClose) props.onClose();
    }

    return h('div', {
      className: 'modal-backdrop',
      role: 'dialog',
      'aria-modal': 'true',
      'aria-label': 'Тур по платформе',
      style: {
        position: 'fixed', inset: 0, background: 'rgba(15,23,42,.45)',
        display: 'grid', placeItems: 'center', zIndex: 60, padding: 20
      }
    },
      h('div', {
        className: 'card',
        style: { maxWidth: 520, width: '100%', padding: 22, background: 'var(--surface-card, #fff)' }
      },
        h('div', { className: 'small muted' }, 'Шаг ' + (index + 1) + ' из ' + STEPS.length),
        h('h2', { style: { margin: '6px 0 8px', fontSize: 20 } }, step.title),
        h('p', { style: { margin: 0, lineHeight: 1.55 } }, step.text),
        h('div', { className: 'row', style: { gap: 6, marginTop: 14 } },
          STEPS.map(function (item, i) {
            return h('span', {
              key: item.title,
              'aria-hidden': 'true',
              style: {
                width: 8, height: 8, borderRadius: 4,
                background: i === index ? 'var(--accent, #2563eb)' : 'var(--border-strong, #cbd5e1)'
              }
            });
          })),
        h('div', { className: 'row', style: { gap: 10, marginTop: 18, justifyContent: 'flex-end' } },
          h(P.Button, { variant: 'ghost', onClick: finish }, index === 0 ? 'Пропустить' : 'Закрыть'),
          index > 0 ? h(P.Button, {
            variant: 'secondary',
            onClick: function () { setIndex(index - 1); }
          }, 'Назад') : null,
          h(P.Button, {
            variant: 'primary',
            onClick: function () {
              if (last) {
                finish();
              } else {
                setIndex(index + 1);
              }
            }
          }, last ? 'Начать работу' : 'Далее')))
    );
  }

  window.Onboarding = { Tour: Tour, shouldShow: shouldShow, markDone: markDone, KEY: KEY, STEPS: STEPS };  /* ------------------------------------------------------------------ */
  /* Контекстные подсказки (legacy INT-06)                              */
  /* ------------------------------------------------------------------ */

  var PAGE_HELP = {
    '/dashboard': 'Сводка по организации: сколько проектов в работе, на проверке и завершено, и что менялось последним.',
    '/board': 'Доска по этапам: перетаскивания нет — этап меняется действиями в карточке проекта (утверждение фактов, расчёт, финализация).',
    '/projects': 'Список проектов: поиск по названию/коду, фильтр по этапу. Карточка проекта открывается кликом по строке.',
    '/projects/:id': 'Карточка проекта: сверху готовность к отчёту и стоимость, ниже — вкладки от документов до отчётов.',
    '/documents': 'Документы: загрузите PDF/DOCX/XLSX, сервис проверит тип и контрольную сумму и извлечёт текст.',
    '/facts': 'Факты: извлечённые значения нужно утвердить или отклонить; конфликты блокируют расчёт.',
    '/comparables': 'Аналоги: подбор идёт по рыночным данным, утверждение фиксирует снимок цены и адреса.',
    '/calculation': 'Расчёт: выберите методику, запустите и утвердите результат — стоимость появится в карточке проекта.',
    '/validation': 'Проверка: ошибки блокируют финализацию, предупреждения требуют явного подтверждения.',
    '/reports': 'Отчёты: каждая версия сохраняется отдельно; DOCX/PDF/XLSX скачиваются по правам.',
    '/analytics': 'Аналитика рынка: KPI считаются по витрине (быстро), диапазоны по районам — по истории.',
    '/profile': 'Профиль: ФИО, СРО и формат отчёта по умолчанию — они попадают в подпись DOCX.',
    '/audit': 'Аудит: журнал действий и уведомления по вашим проектам.',
    '/admin': 'Администрирование: участники, роли и лицензии организации.'
  };

  function helpForPath(path) {
    if (!path) return PAGE_HELP['/projects'];
    if (PAGE_HELP[path]) return PAGE_HELP[path];
    var segments = String(path).split('/').filter(Boolean);
    if (segments[0] === 'projects' && segments.length > 2) {
      return PAGE_HELP['/' + segments[2]] || PAGE_HELP['/projects/:id'];
    }
    if (segments[0] === 'projects') return PAGE_HELP['/projects'];
    return PAGE_HELP['/' + segments[0]] || 'Подсказка для этого экрана пока не добавлена.';
  }

  function HelpButton(props) {
    var [open, setOpen] = React.useState(false);
    var text = helpForPath(props.path);
    return h('div', { style: { position: 'relative' } },
      h(P.IconButton, {
        'aria-label': 'Подсказка по экрану',
        onClick: function () { setOpen(!open); }
      }, h(P.Icon, { name: 'help-circle', size: 18 })),
      open
        ? h('div', {
            role: 'dialog',
            'aria-label': 'Подсказка',
            className: 'card',
            style: {
              position: 'absolute', right: 0, top: 40, width: 320, padding: 12, zIndex: 40,
              boxShadow: '0 8px 24px rgba(15,23,42,.18)', background: 'var(--surface-card, #fff)'
            }
          },
          h('div', { className: 'small' }, text),
          h('div', { style: { marginTop: 8, textAlign: 'right' } },
            h(P.Button, { variant: 'ghost', size: 'sm', onClick: function () { setOpen(false); } }, 'Понятно')))
        : null
    );
  }

  window.Onboarding = {
    Tour: Tour, shouldShow: shouldShow, markDone: markDone, KEY: KEY, STEPS: STEPS,
    helpForPath: helpForPath, HelpButton: HelpButton, PAGE_HELP: PAGE_HELP
  };
})();