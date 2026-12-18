/* =====================================================================
   Ocenka Platform — полноэкранная карточка объекта недвижимости.
   window.ObjectCard.open({projectId, listingId, observationId,
                           onChanged, onClosed, onOpenCompare})
   window.ObjectCard.close()

   Реализация без сборки: h()-хелпер, vanilla CSS (css/object-card.css).
   Данные — GET /api/v1/projects/{id}/objects/{listing_id} (Market через core).
   Действия — from-object / PATCH comparables / bulk; после каждого действия
   проект обновляется через onChanged, карточка перечитывается.
   Все изменения DOM (оверлей, блокировка скролла, фокус) живут только пока
   карточка открыта; hash и позиция списка под карточкой не меняются.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P || {};
  var CU = window.CardUtils;

  if (!CU || typeof window.React === 'undefined' || typeof window.ReactDOM === 'undefined') {
    console.error('ObjectCard: не загружены React/ReactDOM/CardUtils');
    return;
  }

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var TITLE_ID = 'oc-object-title';
  var PHOTO_THUMB_LIMIT = 12;
  var ZOOM_MIN = 1;
  var ZOOM_MAX = 3;
  var ZOOM_STEP = 0.25;
  var DESC_THRESHOLD = 260;

  var ACTION_SUCCESS = {
    'from-object': 'Объект добавлен в аналоги (предложен).',
    approve: 'Аналог утверждён, снимок зафиксирован.',
    reject: 'Аналог отклонён.',
    unapprove: 'Утверждение снято — аналог возвращён в выбранные.',
    exclude: 'Аналог исключён из выборки.',
    restore: 'Аналог возвращён в кандидаты.'
  };

  var AREA_LABEL = {
    apartment: 'Общая площадь',
    room: 'Площадь комнаты',
    house: 'Площадь дома',
    land: 'Площадь участка',
    commercial: 'Площадь',
    garage: 'Площадь'
  };

  /* ------------------------------------------------------------------ */
  /* Small DOM/React helpers                                            */
  /* ------------------------------------------------------------------ */

  function cx() {
    return U && typeof U.cx === 'function' ? U.cx.apply(null, arguments) : Array.prototype.slice.call(arguments).filter(Boolean).join(' ');
  }

  function ic(name, size) {
    if (!P || typeof P.Icon !== 'function') return null;
    return h(P.Icon, { name: name, size: size || 18, className: 'oc-ic' });
  }

  function toast(message, options) {
    try {
      if (window.Toast && typeof window.Toast.push === 'function') return window.Toast.push(message, options || {});
    } catch (error) { /* noop */ }
    return null;
  }

  function toastError(error) {
    try {
      if (window.Toast && typeof window.Toast.error === 'function') return window.Toast.error(error);
    } catch (e) { /* noop */ }
    return toast(CU.errorMessage(error), { tone: 'danger' });
  }

  function isAbort(error) {
    try {
      if (window.API && typeof window.API.isAbort === 'function') return window.API.isAbort(error);
    } catch (e) { /* noop */ }
    return !!error && (error.aborted === true || error.name === 'AbortError');
  }

  function reducedMotion() {
    try {
      return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    } catch (error) {
      return false;
    }
  }

  function isTypingTarget(target) {
    if (!target || !target.tagName) return false;
    var tag = String(target.tagName).toUpperCase();
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
    return target.isContentEditable === true;
  }

  function focusableIn(root) {
    if (!root) return [];
    var selector = 'a[href], button:not([disabled]), summary, input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
    var list = Array.prototype.slice.call(root.querySelectorAll(selector));
    return list.filter(function (el) {
      if (el.disabled) return false;
      if (el.getAttribute('aria-hidden') === 'true') return false;
      if (el.getAttribute('tabindex') === '-1') return false;
      try {
        if (el.getClientRects().length === 0) return false;
      } catch (e) {
        return false;
      }
      return true;
    });
  }

  function trapTab(shift, root) {
    if (!root) return;
    var nodes = focusableIn(root);
    if (!nodes.length) {
      try { root.focus({ preventScroll: true }); } catch (e) { /* noop */ }
      return;
    }
    var active = document.activeElement;
    var idx = nodes.indexOf(active);
    var next;
    if (idx === -1) next = shift ? nodes[nodes.length - 1] : nodes[0];
    else if (shift) next = idx === 0 ? nodes[nodes.length - 1] : nodes[idx - 1];
    else next = idx === nodes.length - 1 ? nodes[0] : nodes[idx + 1];
    try { next.focus({ preventScroll: true }); } catch (e) { try { next.focus(); } catch (e2) { /* noop */ } }
  }

  function keyOfConfig(config) {
    var c = config || {};
    return String(c.projectId || '') + '|' + String(c.listingId || '') + '|' + String(c.observationId || '');
  }

  function buildCardRequest(config) {
    var c = config || {};
    var projectId = String(c.projectId || '').trim();
    var listingId = c.listingId == null ? '' : String(c.listingId).trim();
    var observationId = c.observationId == null ? '' : String(c.observationId).trim();
    if (!projectId) throw new Error('Не указан проект для карточки объекта.');
    if (!listingId && !observationId) throw new Error('Не указан идентификатор объекта.');
    var ref = listingId || ('obs:' + observationId);
    var path = '/projects/' + encodeURIComponent(projectId) + '/objects/' + encodeURIComponent(ref);
    var query = observationId ? { observation_id: observationId } : undefined;
    return { path: path, query: query, projectId: projectId, listingId: listingId, observationId: observationId };
  }

  /* ------------------------------------------------------------------ */
  /* Small presentational pieces                                        */
  /* ------------------------------------------------------------------ */

  function CollapsibleText(props) {
    var text = props.text == null ? '' : String(props.text);
    var threshold = props.threshold == null ? 160 : props.threshold;
    var lines = props.lines == null ? 4 : props.lines;
    var expandedState = React.useState(false);
    var expanded = expandedState[0];
    var setExpanded = expandedState[1];
    if (!text) return null;
    var isLong = text.length > threshold;
    var style = { '--oc-lines': String(lines) };
    return h(
      'div',
      { className: cx('oc-collapsible', isLong && 'oc-collapsible--clamp', expanded && 'is-expanded', props.className), style: style },
      h('span', { className: cx('oc-collapsible__text', props.textClassName) }, text),
      isLong
        ? h(
            'button',
            {
              type: 'button',
              className: 'oc-linkbtn oc-collapsible__toggle',
              'aria-expanded': expanded ? 'true' : 'false',
              onClick: function () { setExpanded(!expanded); }
            },
            expanded ? 'Свернуть' : 'Показать полностью'
          )
        : null
    );
  }

  function valueOrMissing(value, longAt) {
    if (value == null || value === '') return h('span', { className: 'oc-missing' }, CU.MISSING);
    var text = String(value);
    if (text.length > (longAt || 160)) {
      return h(CollapsibleText, { text: text, threshold: longAt || 160, lines: 3 });
    }
    return text;
  }

  function FieldGrid(props) {
    var fields = (props.fields || []).filter(Boolean);
    return h(
      'dl',
      { className: cx('oc-fieldgrid', props.className) },
      fields.map(function (field, index) {
        var value = field.value;
        return h(
          'div',
          { className: 'oc-field', key: (field.key || field.label || 'field') + '-' + index },
          h('dt', { className: 'oc-field__label' }, field.label),
          h(
            'dd',
            { className: cx('oc-field__value', field.mono && 'oc-field__value--mono') },
            valueOrMissing(value, field.longAt || 160)
          )
        );
      })
    );
  }

  function CardSkeleton() {
    return h(
      'div',
      { className: 'oc-skeleton', role: 'status', 'aria-live': 'polite', 'aria-busy': 'true' },
      h('span', { className: 'oc-sr' }, 'Загрузка карточки объекта…'),
      h(
        'div',
        { className: 'oc-skeleton__hero' },
        h('div', { className: 'oc-skel oc-skel--gallery' }),
        h(
          'div',
          { className: 'oc-skeleton__side' },
          h('div', { className: 'oc-skel oc-skel--line oc-skel--w40' }),
          h('div', { className: 'oc-skel oc-skel--line oc-skel--title' }),
          h('div', { className: 'oc-skel oc-skel--line oc-skel--w70' }),
          h('div', { className: 'oc-skel oc-skel--line oc-skel--w55' }),
          h('div', { className: 'oc-skel oc-skel--block' }),
          h('div', { className: 'oc-skel oc-skel--line oc-skel--w80' }),
          h('div', { className: 'oc-skel oc-skel--line oc-skel--w60' })
        )
      ),
      h('div', { className: 'oc-skel oc-skel--row' }),
      h('div', { className: 'oc-skel oc-skel--row' }),
      h('div', { className: 'oc-skel oc-skel--row oc-skel--short' })
    );
  }

  function Banner(props) {
    var b = props.banner;
    if (!b) return null;
    var tone = b.tone || 'info';
    var icon = tone === 'danger' ? 'circle-alert' : tone === 'warning' ? 'triangle-alert' : tone === 'success' ? 'circle-check' : 'info';
    return h(
      'div',
      { className: cx('oc-banner', 'oc-banner--' + tone), role: tone === 'danger' ? 'alert' : 'status' },
      h('span', { className: 'oc-banner__icon', 'aria-hidden': 'true' }, ic(icon, 18)),
      h(
        'div',
        { className: 'oc-banner__main' },
        b.title ? h('div', { className: 'oc-banner__title' }, b.title) : null,
        b.message ? h('div', { className: 'oc-banner__message' }, b.message) : null,
        b.meta ? h('div', { className: 'oc-banner__meta' }, b.meta) : null
      ),
      props.onDismiss
        ? h(
            'button',
            { type: 'button', className: 'oc-iconbtn oc-banner__close', 'aria-label': 'Скрыть уведомление', onClick: props.onDismiss },
            ic('x', 16)
          )
        : null
    );
  }

  function LoadErrorState(props) {
    var view = CU.loadErrorView(props.error);
    return h(
      'div',
      { className: 'oc-error', role: 'alert' },
      h('span', { className: 'oc-error__icon', 'aria-hidden': 'true' }, ic('circle-alert', 34)),
      h('h3', { className: 'oc-error__title' }, view.title),
      h('p', { className: 'oc-error__message' }, view.message),
      view.meta ? h('p', { className: 'oc-error__meta' }, view.meta) : null,
      h(
        'div',
        { className: 'oc-error__actions' },
        h('button', { type: 'button', className: 'oc-btn oc-btn--primary', 'data-oc-action': 'retry-load', onClick: props.onRetry }, ic('refresh-cw', 16), h('span', null, 'Повторить')),
        h('button', { type: 'button', className: 'oc-btn oc-btn--secondary', 'data-oc-action': 'close-error', onClick: props.onClose }, 'Закрыть')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Gallery                                                            */
  /* ------------------------------------------------------------------ */

  function Gallery(props) {
    var photos = props.photos || [];
    var count = photos.length;
    var index = Math.max(0, Math.min(props.index || 0, Math.max(0, count - 1)));
    var title = props.title || 'Фотография объекта';
    var policy = props.policy || CU.DEFAULT_PHOTO_POLICY;
    var stripRef = React.useRef(null);
    var thumbs = photos.slice(0, PHOTO_THUMB_LIMIT);

    React.useEffect(function () {
      var strip = stripRef.current;
      if (!strip) return;
      var btn = strip.querySelector('[data-oc-thumb="' + index + '"]');
      if (!btn) return;
      try {
        var er = btn.getBoundingClientRect();
        var sr = strip.getBoundingClientRect();
        if (er.left < sr.left || er.right > sr.right) {
          var left = strip.scrollLeft + (er.left - sr.left) - (sr.width - er.width) / 2;
          var target = Math.max(0, left);
          if (typeof strip.scrollTo === 'function') strip.scrollTo({ left: target, behavior: reducedMotion() ? 'auto' : 'smooth' });
          else strip.scrollLeft = target;
        }
      } catch (error) { /* noop */ }
    }, [index, count]);

    if (!count) {
      return h(
        'div',
        { className: 'oc-gallery', 'data-oc-gallery': 'empty' },
        h(
          'div',
          { className: 'oc-gallery__empty', role: 'status' },
          h('span', { className: 'oc-gallery__empty-icon', 'aria-hidden': 'true' }, ic('image', 34)),
          h('div', { className: 'oc-gallery__empty-title' }, 'Фотографии не предоставлены источником'),
          h('div', { className: 'oc-gallery__empty-text' }, 'В объявлении нет ссылок на изображения. Текст и характеристики доступны ниже.')
        ),
        h(
          'p',
          { className: 'oc-photo-policy', title: policy, 'data-oc-photo-policy': policy },
          h('span', { className: 'oc-photo-policy__icon', 'aria-hidden': 'true' }, ic('info', 14)),
          h('span', null, 'Фото — прямые ссылки на источник. Сервис не скачивает и не проксирует изображения. ', h('span', { className: 'oc-photo-policy__hint' }, 'Политика фото'))
        )
      );
    }

    var currentUrl = photos[index] || '';
    var currentFailed = !!(props.failed && props.failed[currentUrl]);

    return h(
      'div',
      { className: 'oc-gallery', 'data-oc-gallery': String(count) },
      h(
        'div',
        { className: 'oc-gallery__stage' },
        h(
          'button',
          {
            type: 'button',
            className: 'oc-gallery__main',
            onClick: props.onOpen,
            'aria-label': 'Открыть фото ' + (index + 1) + ' из ' + count + ' на весь экран',
            title: currentFailed ? 'Фото недоступно на источнике' : 'Нажмите, чтобы открыть на весь экран',
            'data-oc-gallery-open': 'true'
          },
          currentFailed
            ? h(
                'span',
                { className: 'oc-gallery__placeholder', 'data-oc-photo-failed': 'true' },
                h('span', { className: 'oc-gallery__placeholder-icon', 'aria-hidden': 'true' }, ic('image-off', 34)),
                h('span', { className: 'oc-gallery__placeholder-title' }, 'Фото недоступно на источнике'),
                h('span', { className: 'oc-gallery__placeholder-text' }, 'Изображение не загрузилось по ссылке источника.')
              )
            : h('img', {
                key: currentUrl,
                className: 'oc-gallery__img',
                src: currentUrl,
                alt: title,
                loading: index === 0 ? 'eager' : 'lazy',
                decoding: 'async',
                draggable: false,
                onError: function () { props.onFail(currentUrl); }
              })
        ),
        count > 1
          ? h(
              'button',
              {
                type: 'button',
                className: 'oc-gallery__nav oc-gallery__nav--prev oc-iconbtn',
                'aria-label': 'Предыдущее фото',
                onClick: function () { props.onStep(-1); }
              },
              ic('chevron-left', 22)
            )
          : null,
        count > 1
          ? h(
              'button',
              {
                type: 'button',
                className: 'oc-gallery__nav oc-gallery__nav--next oc-iconbtn',
                'aria-label': 'Следующее фото',
                onClick: function () { props.onStep(1); }
              },
              ic('chevron-right', 22)
            )
          : null,
        h('span', { className: 'oc-gallery__counter', 'data-oc-photo-counter': 'true', 'aria-live': 'polite' }, (index + 1) + ' / ' + count)
      ),
      h(
        'div',
        { className: 'oc-thumbs', ref: stripRef, role: 'group', 'aria-label': 'Миниатюры фотографий', 'data-oc-thumbs': 'true' },
        thumbs.map(function (url, i) {
          var active = i === index;
          var failed = !!(props.failed && props.failed[url]);
          return h(
            'button',
            {
              key: url + '-' + i,
              type: 'button',
              className: cx('oc-thumb', active && 'is-active'),
              'data-oc-thumb': String(i),
              'aria-label': 'Фото ' + (i + 1) + ' — открыть на весь экран',
              'aria-current': active ? 'true' : undefined,
              onClick: function () { props.onSelect(i); }
            },
            failed
              ? h('span', { className: 'oc-thumb__fallback', 'aria-hidden': 'true' }, ic('image-off', 18))
              : h('img', {
                  className: 'oc-thumb__img',
                  src: url,
                  alt: title + ' — фото ' + (i + 1),
                  loading: 'lazy',
                  decoding: 'async',
                  draggable: false,
                  onError: function () { props.onFail(url); }
                })
          );
        })
      ),
      count > PHOTO_THUMB_LIMIT
        ? h('div', { className: 'oc-thumbs__more' }, 'Показаны первые ' + PHOTO_THUMB_LIMIT + ' из ' + count + ' миниатюр. Стрелками можно листать все фото.')
        : null,
      h(
        'p',
        { className: 'oc-photo-policy', title: policy, 'data-oc-photo-policy': policy },
        h('span', { className: 'oc-photo-policy__icon', 'aria-hidden': 'true' }, ic('info', 14)),
        h('span', null, 'Фото — прямые ссылки на источник. Сервис не скачивает и не проксирует изображения. ', h('span', { className: 'oc-photo-policy__hint' }, 'Политика фото'))
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Price block / summary                                              */
  /* ------------------------------------------------------------------ */

  function PriceBlock(props) {
    var view = CU.priceView(props.object);
    return h(
      'div',
      { className: 'oc-priceblock' },
      h('div', { className: 'oc-priceblock__label' }, 'Цена предложения'),
      view.display
        ? h(
            'div',
            { className: 'oc-price', 'data-oc-price': view.priceText || '', title: view.display },
            h('span', { className: 'oc-price__value' }, view.priceText),
            view.rentSuffix ? h('span', { className: 'oc-price__suffix' }, view.rentSuffix) : null
          )
        : h('div', { className: 'oc-price oc-price--empty' }, 'Цена не указана'),
      view.rows.length
        ? h(
            'dl',
            { className: 'oc-price-units' },
            view.rows.map(function (row) {
              return h(
                'div',
                { className: 'oc-price-unit', key: row.key },
                h('dt', null, row.label),
                h('dd', null, row.value)
              );
            })
          )
        : null
    );
  }

  function quickFacts(card) {
    var o = card.object || {};
    var type = CU.clean(o.property_type).toLowerCase();
    var out = [];
    var area = CU.formatArea(o.area_m2);
    if (area) out.push({ label: AREA_LABEL[type] || 'Площадь', value: area });
    if (o.rooms != null && type !== 'land' && type !== 'garage' && type !== 'commercial' && type !== 'apartment' && type !== 'room' && type !== 'house') {
      var roomsUnknown = CU.formatRooms(o.rooms);
      if (roomsUnknown) out.push({ label: 'Комнаты', value: roomsUnknown });
    }
    if (type === 'apartment' || type === 'room' || type === 'house') {
      var rooms = CU.formatRooms(o.rooms);
      if (rooms) out.push({ label: 'Комнаты', value: rooms });
    }
    var floor = CU.formatFloor(o.floor);
    var floorsTotal = CU.formatFloorsTotal(o.floors_total);
    if (floor && floorsTotal) out.push({ label: 'Этаж', value: floor + ' из ' + floorsTotal });
    else if (floor) out.push({ label: 'Этаж', value: floor });
    else if (floorsTotal) out.push({ label: 'Этажность', value: floorsTotal });
    var year = CU.formatYear(o.year_built);
    if (year) out.push({ label: 'Год постройки', value: year });
    if (card.distance_m != null) {
      var dist = CU.formatDistance(card.distance_m);
      if (dist) out.push({ label: 'До объекта оценки', value: '≈ ' + dist });
    }
    return out;
  }

  function Summary(props) {
    var card = props.card;
    var o = card.object || {};
    var actual = CU.actualityMeta(card.actuality, o.is_active);
    var analog = card.analog;
    var analogInfo = analog ? CU.analogMeta(analog.status) : null;
    var addressMain = o.address || [o.city, o.region].filter(Boolean).join(', ') || 'Адрес не указан';
    var addressSub = [o.region, o.city, o.district].filter(Boolean).join(' · ');
    var facts = quickFacts(card);
    var deal = CU.dealFullLabel(o);
    var typeLabel = CU.propertyTypeLabel(o.property_type);

    return h(
      'div',
      { className: 'oc-summary' },
      h(PriceBlock, { object: o }),
      h(
        'div',
        { className: cx('oc-location', !o.address && 'oc-location--empty') },
        h('span', { className: 'oc-location__icon', 'aria-hidden': 'true' }, ic('map-pin', 18)),
        h(
          'div',
          { className: 'oc-location__text' },
          h('div', { className: 'oc-location__main' }, addressMain),
          addressSub ? h('div', { className: 'oc-location__sub' }, addressSub) : null
        )
      ),
      h(
        'div',
        { className: 'oc-badges' },
        h('span', { className: 'oc-badge oc-badge--neutral' }, ic('building-2', 14), h('span', null, typeLabel)),
        deal ? h('span', { className: 'oc-badge oc-badge--neutral' }, h('span', null, deal)) : null,
        h('span', { className: cx('oc-badge', 'oc-badge--' + actual.tone) }, ic(actual.icon, 14), h('span', null, actual.label)),
        h('span', { className: 'oc-badge oc-badge--caveat' }, ic('info', 14), h('span', null, CU.SALE_CAVEAT)),
        analog
          ? h('span', { className: 'oc-badge oc-badge--analog' }, h('span', null, 'В аналогах: ' + analogInfo.label))
          : null
      ),
      facts.length
        ? h(
            'dl',
            { className: 'oc-quickfacts' },
            facts.map(function (fact, i) {
              return h(
                'div',
                { className: 'oc-quickfact', key: fact.label + '-' + i },
                h('dt', null, fact.label),
                h('dd', null, fact.value)
              );
            })
          )
        : null,
      analog
        ? h(
            'div',
            { className: 'oc-analog' },
            h(
              'div',
              { className: 'oc-analog__head' },
              h('span', { className: 'oc-analog__title' }, ic('badge-check', 16), h('span', null, 'Аналог в проекте')),
              h('span', { className: cx('oc-badge', 'oc-badge--' + analogInfo.tone) }, analogInfo.label)
            ),
            analog.selection_reason ? h('div', { className: 'oc-analog__reason' }, 'Причина выбора: ' + analog.selection_reason) : null,
            (analog.rank != null || analog.score != null || analog.approved_at)
              ? h(
                  'div',
                  { className: 'oc-analog__meta' },
                  analog.rank != null ? h('span', null, 'Ранг: ' + analog.rank) : null,
                  analog.score != null ? h('span', null, 'Оценка сходства: ' + CU.fmtNumber(analog.score, 3)) : null,
                  analog.approved_at ? h('span', null, 'Утверждён: ' + (CU.formatDateTime(analog.approved_at) || '—')) : null
                )
              : null
          )
        : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Main information & actuality                                       */
  /* ------------------------------------------------------------------ */

  function mainInfoFields(card) {
    var o = card.object || {};
    var a = card.actuality || {};
    var fields = [
      { key: 'category', label: 'Категория', value: o.category || (o.property_type ? CU.propertyTypeLabel(o.property_type) : null) },
      { key: 'deal', label: 'Тип сделки', value: CU.dealFullLabel(o) },
      { key: 'address', label: 'Адрес', value: o.address || null },
      { key: 'region', label: 'Регион', value: o.region || null },
      { key: 'city', label: 'Город', value: o.city || null },
      { key: 'district', label: 'Район', value: o.district || null },
      { key: 'coords', label: 'Координаты', value: CU.formatCoords(o.lat, o.lon) },
      { key: 'source', label: 'Источник', value: o.source_code ? (CU.sourceName(o.source_code) + ' · ' + o.source_code) : null },
      { key: 'published', label: 'Дата публикации', value: CU.formatDateTime(o.published_at) },
      { key: 'updated', label: 'Дата обновления', value: CU.formatDateTime(o.updated_at) },
      { key: 'observed', label: 'Дата наблюдения', value: CU.formatDateTime(o.observed_at) },
      { key: 'checked', label: 'Последняя проверка', value: CU.formatDateTime(a.last_checked_at || o.last_checked_at) },
      { key: 'listing', label: 'ID объявления', value: o.listing_id || null, mono: true },
      { key: 'observation', label: 'ID наблюдения', value: o.observation_id || null, mono: true }
    ];
    if (card.distance_m != null) {
      var dist = CU.formatDistance(card.distance_m);
      if (dist) {
        fields.splice(7, 0, { key: 'distance', label: 'Расстояние до объекта оценки', value: '≈ ' + dist });
      }
    }
    return fields;
  }

  function ActualityBlock(props) {
    var card = props.card;
    var o = card.object || {};
    var a = card.actuality || {};
    var meta = CU.actualityMeta(a, o.is_active);
    var checks = Array.isArray(a.checks) ? a.checks : [];
    var sourceText = a.source === 'ads_actual_checks'
      ? 'Проверки актуальности (ads_actual_checks)'
      : a.source === 'ads_listings'
        ? 'Флаг объявления (ads_listings)'
        : a.source === 'ads_versions'
          ? 'Флаг версии источника (ads_versions)'
          : (a.source ? a.source : CU.MISSING);
    var note = a.note || meta.description;

    return h(
      'div',
      { className: 'oc-actuality', 'data-oc-actuality': meta.status },
      h(
        'div',
        { className: 'oc-actuality__badges' },
        h('span', { className: cx('oc-badge', 'oc-badge--' + meta.tone) }, ic(meta.icon, 14), h('span', null, meta.label)),
        h('span', { className: 'oc-badge oc-badge--caveat' }, ic('info', 14), h('span', null, CU.SALE_CAVEAT))
      ),
      h(
        'dl',
        { className: 'oc-inlinefacts' },
        h('div', null, h('dt', null, 'is_active'), h('dd', null, meta.isActiveText)),
        h('div', null, h('dt', null, 'Последняя проверка'), h('dd', null, CU.formatDateTime(a.last_checked_at || o.last_checked_at) || CU.MISSING)),
        h('div', null, h('dt', null, 'Источник статуса'), h('dd', null, sourceText)),
        h('div', null, h('dt', null, 'Проверок в истории'), h('dd', null, String(checks.length)))
      ),
      h(
        'div',
        { className: 'oc-caveat' },
        h('strong', null, 'Не подтверждённая продажа. '),
        'Актуальность показывает только статус объявления в источнике и не подтверждает факт продажи или снятия объекта с публикации.'
      ),
      note ? h('p', { className: 'oc-note' }, h('span', { className: 'oc-note__icon', 'aria-hidden': 'true' }, ic('info', 14)), h('span', null, note)) : null,
      h(
        'div',
        { className: 'oc-checks' },
        h('h4', { className: 'oc-subhead' }, 'История проверок актуальности', h('span', { className: 'oc-count' }, String(checks.length))),
        checks.length
          ? h(
              'ul',
              { className: 'oc-checks__list', 'aria-label': 'История проверок актуальности' },
              checks.map(function (check, i) {
                var active = check.is_actual === true;
                return h(
                  'li',
                  { className: 'oc-checks__item', key: (check.checked_at || 'check') + '-' + i },
                  h('span', { className: 'oc-checks__date' }, CU.formatDateTime(check.checked_at) || '—'),
                  h('span', { className: cx('oc-badge', 'oc-badge--' + (active ? 'success' : 'neutral')) }, active ? 'Актуально' : 'Не актуально')
                );
              })
            )
          : h('p', { className: 'oc-muted-note' }, 'Проверки актуальности не проводились — история проверок пуста.')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Description & characteristics                                      */
  /* ------------------------------------------------------------------ */

  function DescriptionBlock(props) {
    var description = props.object && props.object.description ? String(props.object.description) : '';
    if (!description) {
      return h('p', { className: 'oc-muted-note' }, 'Описание отсутствует — источник не передал текст объявления.');
    }
    return h(
      'div',
      { className: 'oc-desc' },
      h(CollapsibleText, { text: description, threshold: DESC_THRESHOLD, lines: 6, className: 'oc-desc__box', textClassName: 'oc-desc__text' })
    );
  }

  function CharacteristicsBlock(props) {
    var o = props.object || {};
    var attrs = Array.isArray(o.attributes) ? o.attributes : [];
    var resolved = CU.resolveCharacteristics(o);
    var extra = CU.extraAttributeGroups(attrs, resolved.used);
    var extraCount = extra.reduce(function (sum, group) { return sum + group.items.length; }, 0);
    var knownTypes = { apartment: 1, room: 1, house: 1, land: 1, commercial: 1, garage: 1 };
    var isKnown = !!knownTypes[CU.clean(o.property_type).toLowerCase()];

    return h(
      'div',
      { className: 'oc-chars' },
      !isKnown
        ? h('p', { className: 'oc-muted-note' }, 'Тип объекта не указан или не распознан — показаны общие характеристики. Отсутствующие поля отмечены как «нет данных».')
        : null,
      resolved.sections.map(function (section) {
        return h(
          'div',
          { className: 'oc-char-section', key: section.id },
          h('h4', { className: 'oc-subhead' }, section.title),
          h(FieldGrid, { fields: section.fields })
        );
      }),
      h(
        'p',
        { className: 'oc-muted-note oc-muted-note--tight' },
        'Поля с отметкой «нет данных» отсутствуют в карточке источника; нулевые значения не подставляются.'
      ),
      extraCount
        ? h(
            'details',
            { className: 'oc-details oc-extraattrs', open: extraCount <= 8 ? true : undefined, 'data-oc-section': 'extra-attributes' },
            h(
              'summary',
              { className: 'oc-details__summary' },
              h('span', { className: 'oc-details__chev', 'aria-hidden': 'true' }, ic('chevron-down', 16)),
              h('span', null, 'Прочие характеристики'),
              h('span', { className: 'oc-count' }, String(extraCount))
            ),
            h(
              'div',
              { className: 'oc-details__body' },
              extra.map(function (group) {
                return h(
                  'div',
                  { className: 'oc-extraattrs__group', key: group.name },
                  h('h5', { className: 'oc-extraattrs__title' }, group.name),
                  h(
                    'dl',
                    { className: 'oc-attrlist' },
                    group.items.map(function (item, i) {
                      return h(
                        'div',
                        { className: 'oc-attrlist__row', key: item.key + '-' + i },
                        h('dt', { className: 'oc-attrlist__key' }, item.key),
                        h('dd', { className: 'oc-attrlist__value' }, valueOrMissing(item.value, 140))
                      );
                    })
                  )
                );
              })
            )
          )
        : h('p', { className: 'oc-muted-note' }, 'Прочие характеристики и параметры источника отсутствуют.')
    );
  }

  function AdditionalParamsBlock(props) {
    var list = CU.filterParams(props.params || []);
    return h(
      'details',
      { className: 'oc-details oc-params', 'data-oc-section': 'additional' },
      h(
        'summary',
        { className: 'oc-details__summary' },
        h('span', { className: 'oc-details__chev', 'aria-hidden': 'true' }, ic('chevron-down', 16)),
        h('span', null, 'Дополнительные параметры'),
        h('span', { className: 'oc-count' }, String(list.length))
      ),
      h(
        'div',
        { className: 'oc-details__body' },
        list.length
          ? h(
              'div',
              { className: 'oc-paramswrap' },
              h(
                'table',
                { className: 'oc-table oc-table--params' },
                h('caption', { className: 'oc-sr' }, 'Дополнительные параметры объявления'),
                h('thead', null, h('tr', null, h('th', { scope: 'col' }, 'Параметр'), h('th', { scope: 'col' }, 'Значение'))),
                h(
                  'tbody',
                  null,
                  list.map(function (param, i) {
                    return h(
                      'tr',
                      { key: param.key + '-' + i },
                      h('td', { className: 'oc-table__key', 'data-label': 'Параметр' }, param.key),
                      h('td', { className: 'oc-table__val', 'data-label': 'Значение' }, valueOrMissing(param.value, 130))
                    );
                  })
                )
              )
            )
          : h('p', { className: 'oc-muted-note' }, 'Дополнительные параметры отсутствуют — источник не передал полный список параметров.')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Price history chart                                                */
  /* ------------------------------------------------------------------ */

  function shortAxisDate(label) {
    var text = String(label || '');
    var m = /^(\d{2})\.(\d{2})\.(\d{4})$/.exec(text);
    return m ? m[1] + '.' + m[2] + '.' + m[3].slice(2) : text;
  }

  function PriceChart(props) {
    var model = props.model;
    var points = model.points || [];
    var currency = props.currency || 'RUB';
    var wrapRef = React.useRef(null);
    var svgRef = React.useRef(null);
    var widthState = React.useState(0);
    var width = widthState[0];
    var setWidth = widthState[1];
    var activeState = React.useState(null);
    var active = activeState[0];
    var setActive = activeState[1];

    React.useEffect(function () {
      var el = wrapRef.current;
      if (!el) return undefined;
      function measure() {
        var w = el.clientWidth;
        if (w > 0) setWidth(Math.round(w));
      }
      measure();
      var ro = null;
      if (window.ResizeObserver) {
        ro = new ResizeObserver(measure);
        try { ro.observe(el); } catch (error) { ro = null; }
      }
      window.addEventListener('resize', measure);
      return function () {
        window.removeEventListener('resize', measure);
        if (ro) ro.disconnect();
      };
    }, []);

    /* При смене набора точек сбрасываем выбранную точку. */
    var pointCount = points.length;
    React.useEffect(function () {
      setActive(null);
    }, [pointCount]);

    if (!points.length) return null;

    var W = width || 640;
    var compact = W < 480;
    var H = compact ? 244 : 286;
    var m = { top: 28, right: compact ? 14 : 22, bottom: 42, left: compact ? 62 : 82 };
    var plotLeft = m.left;
    var plotRight = W - m.right;
    var plotTop = m.top;
    var plotBottom = H - m.bottom;
    var plotW = Math.max(40, plotRight - plotLeft);
    var plotH = Math.max(60, plotBottom - plotTop);
    var padX = Math.min(12, plotW * 0.045);
    var x0 = plotLeft + padX;
    var x1 = plotRight - padX;

    var min = model.min;
    var max = model.max;
    var flat = !(max > min);
    var domainMin = flat ? min - 1 : min;
    var domainMax = flat ? max + 1 : max;
    var t0 = points[0].ts;
    var t1 = points[points.length - 1].ts;
    var coords = points.map(function (p, i) {
      var ratio;
      if (t1 > t0) ratio = (p.ts - t0) / (t1 - t0);
      else ratio = points.length > 1 ? i / (points.length - 1) : 0.5;
      var y = flat ? plotTop + plotH / 2 : plotTop + (1 - (p.price - domainMin) / (domainMax - domainMin)) * plotH;
      return { x: x0 + ratio * (x1 - x0), y: y, p: p };
    });

    var yTicks = flat
      ? [{ y: plotTop + plotH / 2, value: min }]
      : [
          { y: plotTop, value: max },
          { y: plotTop + plotH / 2, value: (min + max) / 2 },
          { y: plotBottom, value: min }
        ];
    var gridYs = flat ? [plotTop + plotH / 2, plotBottom] : [plotTop, plotTop + plotH / 2, plotBottom];

    var tickIdx = [];
    var desired = compact ? 3 : 5;
    if (points.length <= desired) {
      tickIdx = points.map(function (_, i) { return i; });
    } else {
      for (var k = 0; k < desired; k += 1) {
        var idx = Math.round((k * (points.length - 1)) / (desired - 1));
        if (tickIdx.indexOf(idx) === -1) tickIdx.push(idx);
      }
    }
    var kept = [];
    var minGap = compact ? 64 : 86;
    tickIdx.forEach(function (idx) {
      if (!kept.length) { kept.push(idx); return; }
      if (idx === points.length - 1) {
        if (kept.length && coords[idx].x - coords[kept[kept.length - 1]].x < minGap && kept.length > 1) kept.pop();
        kept.push(idx);
        return;
      }
      if (coords[idx].x - coords[kept[kept.length - 1]].x >= minGap) kept.push(idx);
    });

    var linePath = coords.map(function (c, i) { return (i === 0 ? 'M' : 'L') + c.x.toFixed(2) + ' ' + c.y.toFixed(2); }).join(' ');
    var areaPath = 'M' + coords[0].x.toFixed(2) + ' ' + plotBottom.toFixed(2) + ' ' +
      coords.map(function (c) { return 'L' + c.x.toFixed(2) + ' ' + c.y.toFixed(2); }).join(' ') +
      ' L' + coords[coords.length - 1].x.toFixed(2) + ' ' + plotBottom.toFixed(2) + ' Z';

    var jumpIndexes = {};
    (model.jumps || []).forEach(function (j) { jumpIndexes[j.index] = j.dir; });

    var activePoint = active != null && active >= 0 && active < coords.length ? coords[active] : null;
    var activeJump = activePoint && activePoint.p.index > 0 ? (model.jumps || []).filter(function (j) { return j.index === activePoint.p.index; })[0] : null;
    var tipLeft = activePoint ? Math.max(112, Math.min(W - 112, activePoint.x)) : 0;
    var tipAbove = activePoint ? activePoint.y >= 96 : true;
    var tipTop = activePoint ? (tipAbove ? activePoint.y - 14 : activePoint.y + 16) : 0;

    function nearestIndex(clientX) {
      var svg = svgRef.current;
      if (!svg) return null;
      var rect = svg.getBoundingClientRect();
      var scale = rect.width > 0 ? W / rect.width : 1;
      var px = (clientX - rect.left) * scale;
      var best = 0;
      var bestDist = Infinity;
      for (var i = 0; i < coords.length; i += 1) {
        var d = Math.abs(coords[i].x - px);
        if (d < bestDist) { bestDist = d; best = i; }
      }
      return best;
    }

    function onMove(event) {
      var i = nearestIndex(event.clientX);
      if (i != null) setActive(i);
    }
    function onLeave() {
      if (document.activeElement !== wrapRef.current) setActive(null);
    }
    function onFocus() {
      setActive(function (prev) { return prev == null ? points.length - 1 : prev; });
    }
    function onBlur() {
      setActive(null);
    }
    function onKeyDown(event) {
      var key = event.key;
      if (key !== 'ArrowLeft' && key !== 'ArrowRight' && key !== 'Home' && key !== 'End') return;
      event.preventDefault();
      event.stopPropagation();
      setActive(function (prev) {
        var cur = prev == null ? points.length - 1 : prev;
        if (key === 'ArrowLeft') return Math.max(0, cur - 1);
        if (key === 'ArrowRight') return Math.min(points.length - 1, cur + 1);
        if (key === 'Home') return 0;
        return points.length - 1;
      });
    }

    var ariaLabel = 'График цены: ' + points.length + ' точек, минимум ' + (CU.fmtMoney(min, currency) || 'нет данных') +
      ', максимум ' + (CU.fmtMoney(max, currency) || 'нет данных') + '. Стрелки влево и вправо переключают точку.';
    var liveText = activePoint
      ? activePoint.p.dateTimeLabel + ': ' + (activePoint.p.priceText || 'цена не указана') + (activePoint.p.ppmText ? ', цена за квадратный метр ' + activePoint.p.ppmText : '')
      : '';

    return h(
      'div',
      {
        ref: wrapRef,
        className: 'oc-chart',
        'data-oc-chart': 'true',
        'data-oc-local-keys': 'true',
        tabIndex: 0,
        role: 'group',
        'aria-label': ariaLabel,
        onMouseMove: onMove,
        onMouseLeave: onLeave,
        onFocus: onFocus,
        onBlur: onBlur,
        onKeyDown: onKeyDown
      },
      h(
        'svg',
        {
          ref: svgRef,
          className: 'oc-chart__svg',
          viewBox: '0 0 ' + W + ' ' + H,
          width: '100%',
          height: H,
          style: { height: H, width: '100%' },
          'aria-hidden': 'true',
          focusable: 'false'
        },
        h(
          'defs',
          null,
          h(
            'linearGradient',
            { id: 'oc-chart-area', x1: '0', y1: '0', x2: '0', y2: '1' },
            h('stop', { offset: '0%', stopColor: '#1e4a8f', stopOpacity: '0.18' }),
            h('stop', { offset: '100%', stopColor: '#1e4a8f', stopOpacity: '0' })
          )
        ),
        gridYs.map(function (y, i) {
          return h('line', { key: 'grid-' + i, className: 'oc-chart__grid', x1: plotLeft, y1: y, x2: plotRight, y2: y });
        }),
        h('line', { className: 'oc-chart__axis', x1: plotLeft, y1: plotTop, x2: plotLeft, y2: plotBottom }),
        h('line', { className: 'oc-chart__axis', x1: plotLeft, y1: plotBottom, x2: plotRight, y2: plotBottom }),
        yTicks.map(function (t, i) {
          return h(
            'text',
            { key: 'ytick-' + i, className: 'oc-chart__tick', x: plotLeft - 8, y: t.y, textAnchor: 'end', dominantBaseline: 'middle' },
            CU.formatAxisMoney(t.value, currency)
          );
        }),
        h('text', { className: 'oc-chart__axis-title', x: plotLeft, y: 13, textAnchor: 'start' }, 'Цена, ' + (currency === 'USD' ? '$' : currency === 'EUR' ? '€' : '₽')),
        h('text', { className: 'oc-chart__axis-title', x: plotRight, y: H - 4, textAnchor: 'end' }, 'Дата наблюдения'),
        h('path', { className: 'oc-chart__area', d: areaPath, fill: 'url(#oc-chart-area)' }),
        h('path', { className: 'oc-chart__line', d: linePath }),
        kept.map(function (idx) {
          var c = coords[idx];
          var isFirst = idx === 0;
          var isLast = idx === points.length - 1;
          var anchor = isFirst ? 'start' : isLast ? 'end' : 'middle';
          return h(
            'text',
            { key: 'xtick-' + idx, className: 'oc-chart__tick', x: c.x, y: plotBottom + 17, textAnchor: anchor },
            compact ? shortAxisDate(c.p.dateLabel) : c.p.dateLabel
          );
        }),
        h('line', { className: 'oc-chart__cursor', x1: activePoint ? activePoint.x : 0, y1: plotTop, x2: activePoint ? activePoint.x : 0, y2: plotBottom, style: { opacity: activePoint ? 1 : 0 } }),
        coords.map(function (c, i) {
          var dir = jumpIndexes[i] || '';
          var isActive = active === i;
          return h('g', { key: 'pt-' + c.p.ts + '-' + i },
            isActive
              ? h('line', { className: 'oc-chart__guide', x1: c.x, y1: c.y, x2: c.x, y2: plotBottom })
              : null,
            h('circle', {
              className: cx('oc-chart__dot', dir && 'oc-chart__dot--' + dir, isActive && 'is-active'),
              cx: c.x,
              cy: c.y,
              r: isActive ? 6.5 : 4.5,
              'data-point-index': String(i)
            })
          );
        })
      ),
      activePoint
        ? h(
            'div',
            {
              className: cx('oc-chart__tip', tipAbove ? 'oc-chart__tip--above' : 'oc-chart__tip--below'),
              role: 'tooltip',
              style: { left: tipLeft + 'px', top: tipTop + 'px' },
              'data-oc-chart-tip': 'true'
            },
            h('div', { className: 'oc-chart__tip-date' }, activePoint.p.dateTimeLabel),
            h('div', { className: 'oc-chart__tip-row' }, h('span', null, 'Цена'), h('strong', null, activePoint.p.priceText || 'нет данных')),
            h('div', { className: 'oc-chart__tip-row' }, h('span', null, 'Цена за м²'), h('strong', null, activePoint.p.ppmText || 'нет данных')),
            activeJump
              ? h(
                  'div',
                  { className: cx('oc-chart__tip-row', 'oc-chart__tip-row--jump', activeJump.dir === 'up' ? 'is-up' : 'is-down') },
                  h('span', null, 'Изменение'),
                  h('strong', null, (activeJump.dir === 'up' ? '+' : '−') + (CU.fmtMoney(Math.abs(activeJump.delta), currency) || '') + (activeJump.pct != null ? ' (' + (activeJump.pct > 0 ? '+' : '−') + (CU.formatPercent(Math.abs(activeJump.pct), 1) || '') + ')' : ''))
                )
              : null
          )
        : null,
      h('span', { className: 'oc-sr', 'aria-live': 'polite' }, liveText)
    );
  }

  function PriceHistoryBlock(props) {
    var card = props.card;
    var o = card.object || {};
    var currency = o.currency || 'RUB';
    var model = CU.buildPriceHistory(card.price_history, card.meta, o);

    if (!model.hasChart) {
      return h(
        'div',
        { className: 'oc-chart-empty', role: 'status' },
        h('div', { className: 'oc-chart-empty__title' }, 'История цены отсутствует'),
        h(
          'p',
          { className: 'oc-muted-note' },
          model.points.length === 1
            ? 'Доступно одно наблюдение с ценой: ' + model.points[0].dateTimeLabel + ' — ' + (model.points[0].priceText || 'цена не указана') + '. Для графика нужно минимум два наблюдения.'
            : 'В карточке меньше двух наблюдений с ценой — построить график невозможно.'
        )
      );
    }

    var stats = model.stats || {};
    var statItems = [
      { label: 'Точек цены', value: String(model.points.length) },
      { label: 'Минимум', value: CU.fmtMoney(stats.minPrice != null ? stats.minPrice : model.min, currency) || CU.MISSING },
      { label: 'Максимум', value: CU.fmtMoney(stats.maxPrice != null ? stats.maxPrice : model.max, currency) || CU.MISSING },
      { label: 'Изменений цены', value: stats.changes != null ? String(stats.changes) : '—' },
      { label: 'Снижений', value: stats.cuts != null ? String(stats.cuts) : '—' },
      { label: 'Повышений', value: stats.ups != null ? String(stats.ups) : '—' },
      { label: 'Макс. снижение', value: stats.maxCutPct != null ? (CU.formatPercent(stats.maxCutPct, 1) || '—') : '—' }
    ];

    return h(
      'div',
      { className: 'oc-pricehistory' },
      h('div', { className: 'oc-chart-caption' }, 'Цена по наблюдениям, ' + CU.sourceName(o.source_code) + '. Наведите курсор или используйте стрелки ←/→ на графике.'),
      h(PriceChart, { model: model, currency: currency }),
      h(
        'dl',
        { className: 'oc-stats' },
        statItems.map(function (item) {
          return h('div', { className: 'oc-stat', key: item.label }, h('dt', null, item.label), h('dd', null, item.value));
        })
      ),
      model.jumps.length
        ? h(
            'div',
            { className: 'oc-jumps' },
            h('h4', { className: 'oc-subhead' }, 'Скачки цены', h('span', { className: 'oc-count' }, String(model.jumps.length))),
            h(
              'ul',
              { className: 'oc-jumps__list' },
              model.jumps.map(function (j, i) {
                var up = j.dir === 'up';
                return h(
                  'li',
                  { className: cx('oc-jump', up ? 'oc-jump--up' : 'oc-jump--down'), key: j.date + '-' + i },
                  h('span', { className: 'oc-jump__date' }, j.dateTimeLabel),
                  h(
                    'span',
                    { className: 'oc-jump__values' },
                    (CU.fmtMoney(j.from, currency) || '—') + ' → ' + (CU.fmtMoney(j.to, currency) || '—')
                  ),
                  h(
                    'span',
                    { className: 'oc-jump__delta' },
                    ic(up ? 'arrow-up-right' : 'arrow-down-right', 14),
                    (up ? '+' : '−') + (CU.fmtMoney(Math.abs(j.delta), currency) || '') +
                      (j.pct != null ? ' (' + (up ? '+' : '−') + (CU.formatPercent(Math.abs(j.pct), 1) || '') + ')' : '')
                  )
                );
              })
            )
          )
        : h('p', { className: 'oc-muted-note' }, 'Цена за период наблюдений не менялась — скачков не обнаружено.')
    );
  }

  /* ------------------------------------------------------------------ */
  /* History table & changes                                            */
  /* ------------------------------------------------------------------ */

  function HistoryTable(props) {
    var history = props.history || [];
    var o = props.object || {};
    var currency = o.currency || 'RUB';
    var currentObs = o.observation_id || '';
    if (!history.length) {
      return h('p', { className: 'oc-muted-note' }, 'История версий отсутствует — в локальной базе нет сохранённых наблюдений.');
    }
    var rows = history.slice().reverse();
    return h(
      'div',
      { className: 'oc-table-wrap' },
      h(
        'table',
        { className: 'oc-table oc-history-table' },
        h('caption', { className: 'oc-sr' }, 'История версий объявления: дата, цена, площадь, комнаты, этаж, объявление, актуальность'),
        h(
          'thead',
          null,
          h(
            'tr',
            null,
            h('th', { scope: 'col' }, 'Дата'),
            h('th', { scope: 'col' }, 'Цена'),
            h('th', { scope: 'col' }, 'Площадь'),
            h('th', { scope: 'col' }, 'Комнаты'),
            h('th', { scope: 'col' }, 'Этаж'),
            h('th', { scope: 'col' }, 'Объявление'),
            h('th', { scope: 'col' }, 'Актуальность')
          )
        ),
        h(
          'tbody',
          null,
          rows.map(function (item, i) {
            var isCurrent = !!currentObs && item.observation_id === currentObs;
            var activeInfo = CU.isActiveLabel(item.is_active);
            var url = CU.safeUrl(item.source_url);
            return h(
              'tr',
              { key: (item.observation_id || 'ver') + '-' + i, className: isCurrent ? 'is-current' : undefined },
              h('td', { 'data-label': 'Дата' }, CU.formatDateTime(item.observed_at) || '—'),
              h('td', { 'data-label': 'Цена', className: 'oc-table__num' }, CU.fmtMoney(item.price, currency) || '—'),
              h('td', { 'data-label': 'Площадь' }, CU.formatArea(item.area_m2) || '—'),
              h('td', { 'data-label': 'Комнаты' }, CU.formatRoomsShort(item.rooms) || '—'),
              h('td', { 'data-label': 'Этаж' }, CU.formatFloor(item.floor) || '—'),
              h(
                'td',
                { 'data-label': 'Объявление', className: 'oc-history-table__offer' },
                h('div', { className: 'oc-history-table__title' }, item.title || 'Без названия'),
                item.address ? h('div', { className: 'oc-history-table__address' }, item.address) : null,
                h(
                  'div',
                  { className: 'oc-history-table__links' },
                  isCurrent ? h('span', { className: 'oc-badge oc-badge--success oc-badge--xs' }, 'Текущая версия') : null,
                  url
                    ? h(
                        'a',
                        {
                          className: 'oc-inline-link',
                          href: url,
                          target: '_blank',
                          rel: 'noopener noreferrer',
                          'aria-label': 'Открыть версию от ' + (CU.formatDateTime(item.observed_at) || '—') + ' в источнике'
                        },
                        'В источнике',
                        ic('external-link', 12)
                      )
                    : null
                )
              ),
              h(
                'td',
                { 'data-label': 'Актуальность' },
                h('span', { className: cx('oc-badge', 'oc-badge--' + activeInfo.tone) }, activeInfo.label)
              )
            );
          })
        )
      ),
      h('p', { className: 'oc-table-note' }, 'Версии показаны от новых к старым. Актуальность — флаг источника на момент наблюдения, а не подтверждённая продажа.')
    );
  }

  function ChangesList(props) {
    var changes = props.changes || [];
    var o = props.object || {};
    var showAllState = React.useState(false);
    var showAll = showAllState[0];
    var setShowAll = showAllState[1];
    if (!changes.length) {
      return h(
        'p',
        { className: 'oc-muted-note' },
        (props.historyCount || 0) < 2
          ? 'Изменения появятся после второго наблюдения — доступна только одна версия.'
          : 'Изменения между версиями не обнаружены: цена, площадь и основные характеристики не менялись.'
      );
    }
    var LIMIT = 8;
    var visible = showAll ? changes : changes.slice(0, LIMIT);

    function changeValue(field, value) {
      var text = CU.formatChangeValue(field, value, o);
      if (text && text.length > 140) return h(CollapsibleText, { text: text, threshold: 140, lines: 2 });
      return text || '—';
    }

    return h(
      'div',
      { className: 'oc-changes' },
      h(
        'ul',
        { className: 'oc-changes__list', 'aria-label': 'Изменения между версиями' },
        visible.map(function (ch, i) {
          return h(
            'li',
            { className: 'oc-change', key: (ch.field || 'field') + '-' + (ch.observed_at || '') + '-' + i },
            h(
              'div',
              { className: 'oc-change__head' },
              h('span', { className: 'oc-change__field' }, CU.changeLabel(ch.field)),
              h('span', { className: 'oc-change__date' }, CU.formatDateTime(ch.observed_at) || '—')
            ),
            h(
              'div',
              { className: 'oc-change__values' },
              h('span', { className: 'oc-sr' }, 'было '),
              h('span', { className: 'oc-change__from' }, changeValue(ch.field, ch.from)),
              h('span', { className: 'oc-change__arrow', 'aria-hidden': 'true' }, '→'),
              h('span', { className: 'oc-sr' }, ' стало '),
              h('span', { className: 'oc-change__to' }, changeValue(ch.field, ch.to))
            )
          );
        })
      ),
      changes.length > LIMIT
        ? h(
            'button',
            {
              type: 'button',
              className: 'oc-linkbtn oc-changes__toggle',
              'aria-expanded': showAll ? 'true' : 'false',
              onClick: function () { setShowAll(!showAll); }
            },
            showAll ? 'Свернуть изменения' : 'Показать все изменения (' + changes.length + ')'
          )
        : null
    );
  }

  function HistoryBlock(props) {
    var card = props.card;
    var o = card.object || {};
    var history = card.history || [];
    var changes = card.changes || [];
    var meta = card.meta || {};
    var first = meta.first_observed_at || (history.length ? history[0].observed_at : null) || o.observed_at;
    var last = meta.last_observed_at || (history.length ? history[history.length - 1].observed_at : null) || o.observed_at;
    var versions = meta.versions_count != null ? meta.versions_count : history.length;

    return h(
      'div',
      { className: 'oc-history' },
      h(
        'dl',
        { className: 'oc-inlinefacts oc-inlinefacts--history' },
        h('div', null, h('dt', null, 'Первое наблюдение'), h('dd', null, CU.formatDateTime(first) || CU.MISSING)),
        h('div', null, h('dt', null, 'Последнее наблюдение'), h('dd', null, CU.formatDateTime(last) || CU.MISSING)),
        h('div', null, h('dt', null, 'Версий в истории'), h('dd', null, String(versions)))
      ),
      h('h4', { className: 'oc-subhead' }, 'Таблица версий', h('span', { className: 'oc-count' }, String(history.length))),
      h(HistoryTable, { history: history, object: o }),
      h('h4', { className: 'oc-subhead' }, 'Изменения между версиями', h('span', { className: 'oc-count' }, String(changes.length))),
      h(ChangesList, { changes: changes, object: o, historyCount: history.length })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Duplicates                                                         */
  /* ------------------------------------------------------------------ */

  function DuplicatesBlock(props) {
    var card = props.card;
    var dups = card.duplicates || [];
    var warnings = (card.meta && card.meta.warnings) || [];
    var dupWarnings = warnings.filter(function (w) { return /дубл/i.test(w); });
    var o = card.object || {};
    var currency = o.currency || 'RUB';

    if (!dups.length) {
      return h(
        'div',
        { className: 'oc-dups-empty' },
        h(
          'div',
          { className: 'oc-dups-empty__title' },
          ic('copy', 18),
          h('span', null, dupWarnings.length ? 'Потенциальные дубли не обнаружены — эвристика недоступна или не дала результата' : 'Потенциальные дубли не обнаружены')
        ),
        dupWarnings.length
          ? h(
              'ul',
              { className: 'oc-dups-empty__warnings' },
              dupWarnings.map(function (w, i) { return h('li', { key: 'dw-' + i }, w); })
            )
          : h('p', { className: 'oc-muted-note' }, 'Эвристика сравнила объявления по городу, типу, сделке, площади, цене и расстоянию; совпадений не найдено.'),
        h('p', { className: 'oc-muted-note' }, 'Потенциальный дубль — это кандидат по эвристике, а не подтверждение того, что объявления дублируют друг друга.')
      );
    }

    return h(
      'div',
      { className: 'oc-dups' },
      h(
        'p',
        { className: 'oc-muted-note oc-muted-note--tight' },
        'Кандидаты найдены эвристикой (цена, площадь, комнатность, этаж, адрес, расстояние). Это не подтверждение дубля — проверьте объявление в источнике.'
      ),
      dupWarnings.length
        ? h(
            'ul',
            { className: 'oc-dups-empty__warnings' },
            dupWarnings.map(function (w, i) { return h('li', { key: 'dw-' + i }, w); })
          )
        : null,
      h(
        'ul',
        { className: 'oc-dups__list' },
        dups.map(function (dup, i) {
          var title = dup.title || 'Объявление без названия';
          var canOpen = !!dup.listing_id && dup.listing_id !== (o.listing_id || '');
          var dist = dup.distance_m != null ? CU.formatDistance(dup.distance_m) : null;
          var facts = [];
          if (dup.price != null) facts.push({ label: 'Цена', value: CU.fmtMoney(dup.price, currency) || '—' });
          if (dup.area_m2 != null) facts.push({ label: 'Площадь', value: CU.formatArea(dup.area_m2) || '—' });
          if (dup.rooms != null) facts.push({ label: 'Комнаты', value: CU.formatRooms(dup.rooms) || '—' });
          if (dup.floor != null) facts.push({ label: 'Этаж', value: CU.formatFloor(dup.floor) || '—' });
          if (dist) facts.push({ label: 'Расстояние', value: '≈ ' + dist });
          return h(
            'li',
            { className: 'oc-dup', key: (dup.listing_id || 'dup') + '-' + i },
            h(
              'div',
              { className: 'oc-dup__head' },
              h(
                'div',
                { className: 'oc-dup__titles' },
                h('div', { className: 'oc-dup__title' }, title),
                h(
                  'div',
                  { className: 'oc-dup__sub' },
                  h('span', null, dup.source_code ? CU.sourceName(dup.source_code) : 'Источник не указан'),
                  dup.address ? h('span', null, ' · ' + dup.address) : null
                )
              ),
              h(
                'button',
                {
                  type: 'button',
                  className: 'oc-btn oc-btn--secondary oc-btn--sm oc-dup__open',
                  disabled: !canOpen,
                  onClick: function () { if (canOpen) props.onOpen(dup); },
                  'aria-label': 'Открыть карточку дубля: ' + title
                },
                h('span', null, 'Открыть'),
                ic('arrow-up-right', 14)
              )
            ),
            facts.length
              ? h(
                  'dl',
                  { className: 'oc-dup__facts' },
                  facts.map(function (f) { return h('div', { key: f.label }, h('dt', null, f.label), h('dd', null, f.value)); })
                )
              : null,
            (dup.reason || dup.score != null)
              ? h(
                  'div',
                  { className: 'oc-dup__why' },
                  dup.reason ? h('span', null, 'Причина: ' + dup.reason) : null,
                  dup.score != null ? h('span', null, 'Оценка сходства: ' + CU.fmtNumber(dup.score, 3)) : null
                )
              : null,
            h('div', { className: 'oc-dup__id oc-mono' }, dup.listing_id || 'listing_id отсутствует')
          );
        })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Meta & disclaimer                                                  */
  /* ------------------------------------------------------------------ */

  function MetaBlock(props) {
    var card = props.card;
    var meta = card.meta || {};
    var o = card.object || {};
    var warnings = meta.warnings || [];
    var sources = meta.data_sources || [];
    var fields = [
      { key: 'fetched', label: 'Карточка собрана', value: CU.formatDateTime(meta.fetched_at) },
      { key: 'versions', label: 'Версий в истории', value: String(meta.versions_count != null ? meta.versions_count : (card.history || []).length) },
      { key: 'first', label: 'Первое наблюдение', value: CU.formatDateTime(meta.first_observed_at) },
      { key: 'last', label: 'Последнее наблюдение', value: CU.formatDateTime(meta.last_observed_at) },
      { key: 'requested', label: 'Запрошенный ID', value: meta.requested_id || null, mono: true },
      { key: 'resolved', label: 'Способ разрешения', value: meta.resolved_by || null, mono: true }
    ];

    return h(
      'div',
      { className: 'oc-meta' },
      h(
        'div',
        { className: 'oc-disclaimer', role: 'note' },
        h('span', { className: 'oc-disclaimer__icon', 'aria-hidden': 'true' }, ic('triangle-alert', 20)),
        h(
          'div',
          { className: 'oc-disclaimer__body' },
          h('div', { className: 'oc-disclaimer__title' }, 'Исчезновение объявления не равно подтверждённой продаже'),
          h('p', null, meta.disclaimer || CU.DEFAULT_DISCLAIMER),
          h('p', { className: 'oc-disclaimer__small' }, 'Карточка носит справочный характер, не является отчётом об оценке и не подтверждает факт сделки.')
        )
      ),
      h(
        'div',
        { className: 'oc-policy-block' },
        h('h4', { className: 'oc-subhead' }, 'Политика работы с фотографиями'),
        h('p', { className: 'oc-policy-text', title: meta.photo_policy || CU.DEFAULT_PHOTO_POLICY }, meta.photo_policy || CU.DEFAULT_PHOTO_POLICY)
      ),
      h(
        'div',
        { className: 'oc-datasources' },
        h('h4', { className: 'oc-subhead' }, 'Источники данных'),
        sources.length
          ? h(
              'div',
              { className: 'oc-chips' },
              sources.map(function (src, i) { return h('span', { className: 'oc-chip', key: src + '-' + i }, src); })
            )
          : h('p', { className: 'oc-muted-note' }, 'Источники данных не указаны.')
      ),
      h(FieldGrid, { fields: fields, className: 'oc-fieldgrid--meta' }),
      warnings.length
        ? h(
            'details',
            { className: 'oc-details oc-warnings', open: true, 'data-oc-section': 'warnings' },
            h(
              'summary',
              { className: 'oc-details__summary' },
              h('span', { className: 'oc-details__chev', 'aria-hidden': 'true' }, ic('chevron-down', 16)),
              h('span', null, 'Предупреждения источников'),
              h('span', { className: 'oc-count' }, String(warnings.length))
            ),
            h(
              'ul',
              { className: 'oc-warnings__list' },
              warnings.map(function (w, i) { return h('li', { key: 'warn-' + i }, w); })
            )
          )
        : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Lightbox                                                           */
  /* ------------------------------------------------------------------ */

  function Lightbox(props) {
    var photos = props.photos || [];
    var index = props.index;
    var zoom = props.zoom || 1;
    var pan = props.pan || { x: 0, y: 0 };
    var url = photos[index] || '';
    var failed = !!(props.failed && props.failed[url]);
    var title = props.title || 'Фотография объекта';
    var overlayRef = props.overlayRef;
    var stageRef = React.useRef(null);
    var closeRef = React.useRef(null);
    var dragRef = React.useRef(null);
    var draggingState = React.useState(false);
    var dragging = draggingState[0];
    var setDragging = draggingState[1];

    React.useEffect(function () {
      var t = window.setTimeout(function () {
        if (closeRef.current) {
          try { closeRef.current.focus({ preventScroll: true }); } catch (e) { try { closeRef.current.focus(); } catch (e2) { /* noop */ } }
        }
      }, 25);
      return function () { window.clearTimeout(t); };
    }, []);

    React.useEffect(function () {
      var node = overlayRef && overlayRef.current;
      if (!node) return undefined;
      function onWheel(event) {
        event.preventDefault();
        var delta = event.deltaY < 0 ? ZOOM_STEP : -ZOOM_STEP;
        props.onZoomDelta(delta);
      }
      node.addEventListener('wheel', onWheel, { passive: false });
      return function () { node.removeEventListener('wheel', onWheel); };
    }, []);

    function onPointerDown(event) {
      if (zoom <= 1) return;
      if (event.button != null && event.button !== 0) return;
      event.preventDefault();
      dragRef.current = { startX: event.clientX, startY: event.clientY, x: pan.x, y: pan.y, pointerId: event.pointerId };
      setDragging(true);
      try { if (event.currentTarget.setPointerCapture) event.currentTarget.setPointerCapture(event.pointerId); } catch (e) { /* noop */ }
    }
    function onPointerMove(event) {
      var d = dragRef.current;
      if (!d) return;
      var nx = d.x + (event.clientX - d.startX);
      var ny = d.y + (event.clientY - d.startY);
      var stage = stageRef.current;
      var maxX = stage ? Math.max(0, (stage.clientWidth * (zoom - 1)) / 2) : 1000;
      var maxY = stage ? Math.max(0, (stage.clientHeight * (zoom - 1)) / 2) : 1000;
      props.onPanChange(Math.max(-maxX, Math.min(maxX, nx)), Math.max(-maxY, Math.min(maxY, ny)));
    }
    function endDrag() {
      if (!dragRef.current) return;
      dragRef.current = null;
      setDragging(false);
    }

    return h(
      'div',
      {
        ref: overlayRef,
        className: 'oc-lightbox',
        role: 'dialog',
        'aria-modal': 'true',
        'aria-labelledby': 'oc-lightbox-title',
        'data-oc-lightbox': 'true',
        onClick: function (event) { if (event.target === event.currentTarget) props.onClose(); }
      },
      h(
        'div',
        { className: 'oc-lightbox__top' },
        h('div', { className: 'oc-lightbox__title', id: 'oc-lightbox-title', title: title }, title),
        h('div', { className: 'oc-lightbox__counter', 'aria-live': 'polite' }, (index + 1) + ' / ' + photos.length),
        h(
          'button',
          { ref: closeRef, type: 'button', className: 'oc-iconbtn oc-lightbox__close', 'aria-label': 'Закрыть полноэкранный просмотр', onClick: props.onClose },
          ic('x', 22)
        )
      ),
      h(
        'div',
        { className: 'oc-lightbox__stage', ref: stageRef, onClick: function (event) { event.stopPropagation(); } },
        failed
          ? h(
              'div',
              { className: 'oc-lightbox__fallback', role: 'status' },
              h('span', { 'aria-hidden': 'true' }, ic('image-off', 42)),
              h('div', null, 'Фото недоступно на источнике')
            )
          : h('img', {
              key: url,
              className: 'oc-lightbox__img',
              src: url,
              alt: title,
              draggable: false,
              loading: 'eager',
              decoding: 'async',
              style: {
                transform: 'translate(' + pan.x + 'px, ' + pan.y + 'px) scale(' + zoom + ')',
                cursor: zoom > 1 ? (dragging ? 'grabbing' : 'grab') : 'default'
              },
              onError: function () { props.onFail(url); },
              onPointerDown: onPointerDown,
              onPointerMove: onPointerMove,
              onPointerUp: endDrag,
              onPointerCancel: endDrag,
              onDoubleClick: function () { props.onToggleZoom(); }
            })
      ),
      h(
        'div',
        { className: 'oc-lightbox__bar', onClick: function (event) { event.stopPropagation(); } },
        h(
          'button',
          {
            type: 'button',
            className: 'oc-iconbtn oc-lightbox__arrow',
            'aria-label': 'Предыдущее фото',
            disabled: photos.length < 2,
            onClick: function () { props.onStep(-1); }
          },
          ic('chevron-left', 22)
        ),
        h(
          'div',
          { className: 'oc-lightbox__zoom' },
          h(
            'button',
            {
              type: 'button',
              className: 'oc-iconbtn oc-lightbox__zoombtn',
              'aria-label': 'Уменьшить масштаб',
              disabled: zoom <= ZOOM_MIN,
              onClick: function () { props.onZoomDelta(-ZOOM_STEP); }
            },
            ic('zoom-out', 18)
          ),
          h('span', { className: 'oc-lightbox__zoomval', 'aria-live': 'polite', 'data-zoom': String(zoom) }, CU.formatZoom(zoom)),
          h(
            'button',
            {
              type: 'button',
              className: 'oc-iconbtn oc-lightbox__zoombtn',
              'aria-label': 'Увеличить масштаб',
              disabled: zoom >= ZOOM_MAX,
              onClick: function () { props.onZoomDelta(ZOOM_STEP); }
            },
            ic('zoom-in', 18)
          ),
          h(
            'button',
            {
              type: 'button',
              className: 'oc-iconbtn oc-lightbox__zoombtn',
              'aria-label': 'Сбросить масштаб',
              disabled: zoom <= ZOOM_MIN,
              onClick: props.onResetZoom
            },
            ic('rotate-ccw', 16)
          )
        ),
        h(
          'button',
          {
            type: 'button',
            className: 'oc-iconbtn oc-lightbox__arrow',
            'aria-label': 'Следующее фото',
            disabled: photos.length < 2,
            onClick: function () { props.onStep(1); }
          },
          ic('chevron-right', 22)
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Footer actions                                                     */
  /* ------------------------------------------------------------------ */

  function actionPlan(card) {
    var analog = card.analog;
    var status = analog && analog.status ? String(analog.status).toLowerCase() : '';
    var hasId = !!(analog && analog.id);
    var plan = [];
    if (!analog) {
      plan.push({
        action: 'from-object',
        label: 'Добавить в аналоги',
        variant: 'primary',
        icon: 'plus',
        disabled: !(card.object && (card.object.listing_id || card.object.observation_id))
      });
    } else if (status === 'approved') {
      plan.push({ action: 'unapprove', label: 'Снять утверждение', variant: 'secondary', icon: 'rotate-ccw', disabled: !hasId });
      plan.push({ action: 'exclude', label: 'Исключить из выборки', variant: 'danger', icon: 'x', disabled: !hasId });
    } else if (status === 'excluded' || status === 'rejected' || status === 'not_used') {
      plan.push({ action: 'restore', label: 'Вернуть в кандидаты', variant: 'primary', icon: 'rotate-ccw', disabled: !hasId });
    } else {
      plan.push({ action: 'approve', label: 'Утвердить аналог', variant: 'primary', icon: 'check', disabled: !hasId });
      plan.push({ action: 'reject', label: 'Отклонить аналог', variant: 'danger', icon: 'x', disabled: !hasId });
    }
    return plan;
  }

  function Footer(props) {
    var card = props.card;
    var o = card.object || {};
    var analog = card.analog;
    var status = analog && analog.status ? analog.status : '';
    var plan = actionPlan(card);
    var busy = props.busy;
    var compareCount = props.compareCount;
    var sourceUrl = CU.safeUrl(o.source_url);
    var canCompare = !!(o.listing_id || o.observation_id);
    var analogLabel = analog ? CU.analogMeta(status).label : 'не добавлен';

    return h(
      'footer',
      { className: 'oc-foot' },
      h(
        'div',
        { className: 'oc-foot__meta' },
        h('span', null, 'Статус аналога: ', h('strong', null, analogLabel)),
        h('span', { 'aria-live': 'polite' }, 'В сравнении: ', h('strong', null, String(compareCount)))
      ),
      h(
        'div',
        { className: 'oc-foot__actions' },
        plan.map(function (item) {
          var loading = busy === item.action;
          var disabled = !!busy || !!item.disabled;
          return h(
            'button',
            {
              key: item.action,
              type: 'button',
              className: cx('oc-btn', 'oc-btn--' + (item.variant || 'secondary'), loading && 'is-loading'),
              'data-oc-action': item.action,
              disabled: disabled,
              'aria-busy': loading ? 'true' : undefined,
              title: item.disabled ? 'В карточке нет идентификатора аналога — обновите карточку.' : undefined,
              onClick: function () { if (!disabled) props.onAction(item.action); }
            },
            loading ? h('span', { className: 'oc-spin', 'aria-hidden': 'true' }) : (item.icon ? ic(item.icon, 16) : null),
            h('span', null, item.label)
          );
        }),
        h(
          'button',
          {
            type: 'button',
            className: 'oc-btn oc-btn--secondary',
            'data-oc-action': 'compare-add',
            disabled: !!busy || !canCompare,
            onClick: function () { if (!busy && canCompare) props.onAddCompare(); },
            title: 'Сохранить объект в список сравнения (localStorage)'
          },
          ic('plus', 16),
          h('span', null, 'Добавить к сравнению')
        ),
        h(
          'button',
          {
            type: 'button',
            className: 'oc-btn oc-btn--secondary',
            'data-oc-action': 'compare-go',
            disabled: !!busy || compareCount === 0,
            onClick: function () { if (!busy && compareCount > 0) props.onOpenCompare(); },
            title: compareCount === 0 ? 'Сначала добавьте объект к сравнению' : 'Открыть сравнение выбранных объектов'
          },
          ic('columns', 16),
          h('span', null, 'Перейти к сравнению')
        ),
        sourceUrl
          ? h(
              'a',
              {
                className: 'oc-btn oc-btn--secondary oc-btn--source',
                href: sourceUrl,
                target: '_blank',
                rel: 'noopener noreferrer',
                'data-oc-action': 'source',
                title: sourceUrl
              },
              ic('external-link', 16),
              h('span', null, 'Открыть источник')
            )
          : h(
              'button',
              {
                type: 'button',
                className: 'oc-btn oc-btn--secondary oc-btn--source',
                'data-oc-action': 'source',
                disabled: true,
                title: 'Источник не передал ссылку на объявление'
              },
              ic('external-link', 16),
              h('span', null, 'Открыть источник')
            )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Main card component                                                */
  /* ------------------------------------------------------------------ */

  function CardApp(props) {
    var initialConfig = props.config || {};
    var activeState = React.useState(initialConfig);
    var activeConfig = activeState[0];
    var setActiveConfig = activeState[1];
    var stackState = React.useState([]);
    var stack = stackState[0];
    var setStack = stackState[1];
    var phaseState = React.useState('loading');
    var phase = phaseState[0];
    var setPhase = phaseState[1];
    var cardState = React.useState(null);
    var card = cardState[0];
    var setCard = cardState[1];
    var loadErrorState = React.useState(null);
    var loadError = loadErrorState[0];
    var setLoadError = loadErrorState[1];
    var busyState = React.useState(null);
    var busy = busyState[0];
    var setBusy = busyState[1];
    var bannerState = React.useState(null);
    var banner = bannerState[0];
    var setBanner = bannerState[1];
    var photoIndexState = React.useState(0);
    var photoIndex = photoIndexState[0];
    var setPhotoIndex = photoIndexState[1];
    var failedState = React.useState({});
    var failedPhotos = failedState[0];
    var setFailedPhotos = failedState[1];
    var lightboxState = React.useState(null);
    var lightbox = lightboxState[0];
    var setLightbox = lightboxState[1];
    var compareState = React.useState(function () { return CU.readCompareIds(initialConfig.projectId).length; });
    var compareCount = compareState[0];
    var setCompareCount = compareState[1];
    var retryState = React.useState(0);
    var retryTick = retryState[0];
    var setRetryTick = retryState[1];

    var panelRef = React.useRef(null);
    var bodyRef = React.useRef(null);
    var lightboxRef = React.useRef(null);
    var lightboxTriggerRef = React.useRef(null);
    var activeRef = React.useRef(initialConfig);
    var mountedRef = React.useRef(true);
    var busyRef = React.useRef(null);
    var loadAbortRef = React.useRef(null);
    var loadSeqRef = React.useRef(0);
    var firstRequestRef = React.useRef(true);
    var backdropDownRef = React.useRef(false);
    var wasLightboxRef = React.useRef(false);

    var activeKey = keyOfConfig(activeConfig);
    var activeKeyRef = React.useRef(activeKey);
    activeKeyRef.current = activeKey;

    React.useEffect(function () {
      mountedRef.current = true;
      return function () {
        mountedRef.current = false;
        if (loadAbortRef.current) { try { loadAbortRef.current.abort(); } catch (e) { /* noop */ } }
      };
    }, []);

    /* --- ответ на новый ObjectCard.open (включая переход по дублю) --- */
    React.useEffect(function () {
      var next = props.config;
      if (!next) return;
      var prev = activeRef.current;
      if (firstRequestRef.current) {
        firstRequestRef.current = false;
        activeRef.current = next;
        setActiveConfig(next);
        return;
      }
      if (keyOfConfig(prev) === keyOfConfig(next)) {
        activeRef.current = next;
        setActiveConfig(next);
        setRetryTick(function (t) { return t + 1; });
        return;
      }
      setStack(function (s) { return s.concat([prev]); });
      activeRef.current = next;
      setActiveConfig(next);
    }, [props.requestSeq]);

    /* --- загрузка карточки (и повтор после ошибки) --- */
    React.useLayoutEffect(function () {
      var conf = activeRef.current;
      if (loadAbortRef.current) { try { loadAbortRef.current.abort(); } catch (e) { /* noop */ } }
      var ctrl = new AbortController();
      loadAbortRef.current = ctrl;
      var seq = ++loadSeqRef.current;
      setPhotoIndex(0);
      setFailedPhotos({});
      setLightbox(null);
      setBanner(null);
      setBusy(null);
      busyRef.current = null;
      setPhase('loading');
      setLoadError(null);
      setCard(null);
      if (bodyRef.current) bodyRef.current.scrollTop = 0;
      var req;
      try {
        req = buildCardRequest(conf);
      } catch (localError) {
        setLoadError(localError);
        setPhase('error');
        return function () { try { ctrl.abort(); } catch (e) { /* noop */ } };
      }
      if (window.API && typeof window.API.get === 'function') {
        window.API.get(req.path, { query: req.query, signal: ctrl.signal }).then(function (raw) {
          if (seq !== loadSeqRef.current || ctrl.signal.aborted) return;
          var normalized = CU.normalizeCard(raw, conf);
          setCard(normalized);
          setLoadError(null);
          setPhase('ready');
        }).catch(function (error) {
          if (seq !== loadSeqRef.current || isAbort(error)) return;
          setLoadError(error);
          setPhase('error');
        });
      } else {
        setLoadError(new Error('Клиент API не загружен.'));
        setPhase('error');
      }
      return function () { try { ctrl.abort(); } catch (e) { /* noop */ } };
    }, [activeKey, retryTick]);

    /* --- фокус на диалог при открытии/смене объекта --- */
    React.useEffect(function () {
      var timer = window.setTimeout(function () {
        if (panelRef.current) {
          try { panelRef.current.focus({ preventScroll: true }); } catch (e) { try { panelRef.current.focus(); } catch (e2) { /* noop */ } }
        }
      }, 30);
      return function () { window.clearTimeout(timer); };
    }, [activeKey]);

    /* --- inert/aria-hidden фоновой панели, пока открыт полноэкранный просмотр --- */
    React.useEffect(function () {
      if (panelRef.current) {
        try { panelRef.current.inert = !!lightbox; } catch (e) { /* noop */ }
      }
    }, [lightbox]);

    /* --- сравнение: перечитываем localStorage при изменениях --- */
    React.useEffect(function () {
      var pid = activeRef.current ? activeRef.current.projectId : '';
      function sync() { setCompareCount(CU.readCompareIds(pid).length); }
      sync();
      window.addEventListener('storage', sync);
      window.addEventListener('ocenka:compare-changed', sync);
      return function () {
        window.removeEventListener('storage', sync);
        window.removeEventListener('ocenka:compare-changed', sync);
      };
    }, [activeKey]);

    /* --- фокус обратно на триггер после закрытия полноэкранного просмотра --- */
    React.useEffect(function () {
      if (lightbox) {
        wasLightboxRef.current = true;
        return;
      }
      if (wasLightboxRef.current) {
        wasLightboxRef.current = false;
        var trigger = lightboxTriggerRef.current;
        lightboxTriggerRef.current = null;
        window.setTimeout(function () {
          if (trigger && trigger.isConnected && typeof trigger.focus === 'function') {
            try { trigger.focus({ preventScroll: true }); } catch (e) { try { trigger.focus(); } catch (e2) { /* noop */ } }
          }
        }, 0);
      }
    }, [lightbox]);

    var photos = card && card.object && Array.isArray(card.object.photos) ? card.object.photos : [];

    function stepPhoto(delta) {
      if (!photos.length || photos.length < 2) return;
      setPhotoIndex(function (i) {
        var n = ((i + delta) % photos.length + photos.length) % photos.length;
        return n;
      });
      setLightbox(function (lb) {
        if (!lb) return lb;
        return { zoom: 1, x: 0, y: 0 };
      });
    }

    function openLightbox() {
      if (!photos.length) return;
      lightboxTriggerRef.current = document.activeElement;
      setLightbox({ zoom: 1, x: 0, y: 0 });
    }

    function selectPhotoAndOpen(index) {
      if (!photos.length) return;
      setPhotoIndex(index);
      openLightbox();
    }

    function closeLightbox() {
      setLightbox(null);
    }

    function adjustZoom(delta) {
      setLightbox(function (lb) {
        if (!lb) return lb;
        var z = Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, Math.round((lb.zoom + delta) * 100) / 100));
        if (z <= ZOOM_MIN) return { zoom: ZOOM_MIN, x: 0, y: 0 };
        return { zoom: z, x: lb.x, y: lb.y };
      });
    }

    function resetZoom() {
      setLightbox(function (lb) { return lb ? { zoom: 1, x: 0, y: 0 } : lb; });
    }

    function toggleZoom() {
      setLightbox(function (lb) {
        if (!lb) return lb;
        if (lb.zoom > ZOOM_MIN) return { zoom: 1, x: 0, y: 0 };
        return { zoom: 2, x: 0, y: 0 };
      });
    }

    function panTo(x, y) {
      setLightbox(function (lb) { return lb ? { zoom: lb.zoom, x: x, y: y } : lb; });
    }

    function failPhoto(url) {
      if (!url) return;
      setFailedPhotos(function (prev) {
        if (prev[url]) return prev;
        var next = Object.assign({}, prev);
        next[url] = true;
        return next;
      });
    }

    function retryLoad() {
      setRetryTick(function (t) { return t + 1; });
    }

    function goBack() {
      if (!stack.length) return;
      var prev = stack[stack.length - 1];
      setStack(stack.slice(0, -1));
      activeRef.current = prev;
      setActiveConfig(prev);
    }

    function notifyChanged(detail) {
      var cfg = activeRef.current;
      if (!cfg || typeof cfg.onChanged !== 'function') return;
      try {
        var res = cfg.onChanged(detail);
        if (res && typeof res.then === 'function' && typeof res.catch === 'function') res.catch(function () { /* parent reload error is not fatal */ });
      } catch (error) { /* callback errors must not break the card */ }
    }

    function fetchCardNow() {
      var conf = activeRef.current;
      var req = buildCardRequest(conf);
      var ctrl = new AbortController();
      loadAbortRef.current = ctrl;
      var seq = ++loadSeqRef.current;
      return window.API.get(req.path, { query: req.query, signal: ctrl.signal }).then(function (raw) {
        if (seq !== loadSeqRef.current) return null;
        var normalized = CU.normalizeCard(raw, conf);
        if (mountedRef.current) {
          setCard(normalized);
          setLoadError(null);
          setPhase('ready');
        }
        return normalized;
      });
    }

    async function runAction(action) {
      if (busyRef.current || phase !== 'ready' || !card) return;
      var conf = activeRef.current;
      var current = card;
      var obj = current.object || {};
      var analog = current.analog;
      var revision = current.project && current.project.revision != null ? current.project.revision : undefined;
      var base = '/projects/' + encodeURIComponent(conf.projectId);
      busyRef.current = action;
      setBusy(action);
      setBanner(null);
      try {
        var requestPromise;
        if (action === 'from-object') {
          var body = {
            listing_id: obj.listing_id || conf.listingId || '',
            observation_id: obj.observation_id || conf.observationId || '',
            expected_revision: revision
          };
          if (conf.selectionReason) body.selection_reason = String(conf.selectionReason);
          if (revIsMissing(revision)) throw new Error('В карточке не указана ревизия проекта — обновите карточку и повторите действие.');
          if (!body.listing_id && !body.observation_id) throw new Error('В карточке нет идентификатора объекта — добавление в аналоги невозможно.');
          requestPromise = window.API.post(base + '/comparables/from-object', body);
        } else if (action === 'approve' || action === 'reject') {
          if (!analog || !analog.id) throw new Error('В карточке нет идентификатора аналога — обновите карточку.');
          if (revIsMissing(revision)) throw new Error('В карточке не указана ревизия проекта — обновите карточку и повторите действие.');
          requestPromise = window.API.patch(base + '/comparables/' + encodeURIComponent(analog.id), {
            status: action === 'approve' ? 'approved' : 'rejected',
            expected_revision: revision
          });
        } else if (action === 'unapprove' || action === 'exclude' || action === 'restore') {
          if (!analog || !analog.id) throw new Error('В карточке нет идентификатора аналога — обновите карточку.');
          if (revIsMissing(revision)) throw new Error('В карточке не указана ревизия проекта — обновите карточку и повторите действие.');
          requestPromise = window.API.post(base + '/comparables/bulk', {
            action: action,
            ids: [analog.id],
            expected_revision: revision
          });
        } else {
          throw new Error('Неизвестное действие.');
        }

        var result = await requestPromise;
        var successMessage = ACTION_SUCCESS[action] || 'Действие выполнено.';
        notifyChanged({
          action: action,
          result: result,
          projectId: conf.projectId,
          listingId: obj.listing_id || conf.listingId || '',
          observationId: obj.observation_id || conf.observationId || ''
        });
        if (!mountedRef.current) {
          toast(successMessage, { tone: 'success' });
          return;
        }
        toast(successMessage, { tone: 'success' });
        try {
          await fetchCardNow();
        } catch (refreshError) {
          if (!isAbort(refreshError) && mountedRef.current) {
            setBanner({
              tone: 'warning',
              title: 'Действие выполнено, но карточка не обновилась',
              message: CU.errorMessage(refreshError),
              meta: CU.errorMeta(refreshError)
            });
            toast('Действие выполнено, но карточку не удалось перечитать.', { tone: 'warning' });
          }
        }
      } catch (error) {
        if (isAbort(error)) return;
        var failure = error || {};
        var status = failure.status ? Number(failure.status) : 0;
        var code = CU.clean(failure.code);
        if (code === 'revision_conflict' || (status === 409 && /revision/i.test(code))) {
          var reloadError = null;
          try { await fetchCardNow(); } catch (e) { reloadError = e; }
          if (!mountedRef.current) return;
          if (reloadError) {
            setBanner({
              tone: 'danger',
              title: 'Ревизия проекта изменилась',
              message: 'Не удалось перечитать карточку: ' + CU.errorMessage(reloadError),
              meta: CU.errorMeta(reloadError)
            });
          } else {
            var conflictMessage = 'Данные проекта изменились. Карточка перечитана — проверьте статус аналога и повторите действие.';
            setBanner({ tone: 'warning', title: 'Ревизия проекта изменилась', message: conflictMessage });
            toast(conflictMessage, { tone: 'warning' });
          }
          return;
        }
        if (code === 'comparable_duplicate' || (action === 'from-object' && status === 409 && /уже добавлен/i.test(String(failure.detail || '')))) {
          try { await fetchCardNow(); } catch (e) { /* keep the current card */ }
          if (!mountedRef.current) return;
          var dupMessage = 'Этот объект уже добавлен в аналоги проекта. Статус аналога обновлён.';
          setBanner({ tone: 'info', title: 'Объект уже в аналогах', message: dupMessage });
          toast(dupMessage, { tone: 'warning' });
          return;
        }
        if (!mountedRef.current) {
          toastError(error);
          return;
        }
        var view = CU.actionErrorView(error, action);
        setBanner({ tone: 'danger', title: view.title, message: view.message, meta: view.meta });
        toastError(error);
      } finally {
        busyRef.current = null;
        if (mountedRef.current) setBusy(null);
      }
    }

    function revIsMissing(rev) {
      return rev == null || !isFinite(Number(rev));
    }

    function handleAddCompare() {
      var current = card;
      var conf = activeRef.current;
      if (!current || !conf) return;
      var o = current.object || {};
      var id = String(o.listing_id || conf.listingId || o.observation_id || conf.observationId || '').trim();
      if (!id) {
        toast('Не удалось определить идентификатор объекта для сравнения.', { tone: 'danger' });
        return;
      }
      var res = CU.addCompareId(conf.projectId, id);
      if (!res || !res.ok) {
        toast('Не удалось сохранить сравнение: localStorage недоступен.', { tone: 'danger' });
        return;
      }
      setCompareCount(res.ids.length);
      try {
        window.dispatchEvent(new CustomEvent('ocenka:compare-changed', { detail: { projectId: conf.projectId, ids: res.ids } }));
      } catch (error) { /* noop */ }
      if (res.added) toast('Добавлено к сравнению (' + res.ids.length + ')', { tone: 'success' });
      else toast('Уже в сравнении (' + res.ids.length + ')', { tone: 'default' });
    }

    function handleOpenCompare() {
      var conf = activeRef.current;
      if (!conf) return;
      var callback = conf.onOpenCompare;
      props.onRequestClose();
      if (typeof callback === 'function') {
        try { callback(conf.projectId); return; } catch (error) { /* fall back to hash */ }
      }
      try {
        window.location.hash = '#/projects/' + conf.projectId + '/compare';
      } catch (error) { /* noop */ }
    }

    function handleOpenDuplicate(dup) {
      if (!dup || !dup.listing_id) return;
      var conf = activeRef.current;
      if (!conf) return;
      var next = Object.assign({}, conf, { listingId: dup.listing_id, observationId: '' });
      if (window.ObjectCard && typeof window.ObjectCard.open === 'function') {
        window.ObjectCard.open(next);
      }
    }

    /* --- keyboard: Esc / Tab-trap / gallery arrows / lightbox --- */
    React.useEffect(function () {
      function onKeyDown(event) {
        if (event.defaultPrevented) return;
        var target = event.target;
        var isLightbox = !!lightbox;
        if (event.key === 'Escape') {
          event.preventDefault();
          event.stopPropagation();
          if (isLightbox) closeLightbox();
          else props.onRequestClose();
          return;
        }
        if (event.key === 'Tab') {
          event.preventDefault();
          event.stopPropagation();
          trapTab(event.shiftKey, isLightbox ? lightboxRef.current : panelRef.current);
          return;
        }
        if (isLightbox) {
          if (event.altKey || event.ctrlKey || event.metaKey) return;
          if (event.key === 'ArrowLeft') { event.preventDefault(); event.stopPropagation(); stepPhoto(-1); return; }
          if (event.key === 'ArrowRight') { event.preventDefault(); event.stopPropagation(); stepPhoto(1); return; }
          if (event.key === '+' || event.key === '=') { event.preventDefault(); event.stopPropagation(); adjustZoom(ZOOM_STEP); return; }
          if (event.key === '-' || event.key === '_') { event.preventDefault(); event.stopPropagation(); adjustZoom(-ZOOM_STEP); return; }
          if (event.key === '0') { event.preventDefault(); event.stopPropagation(); resetZoom(); return; }
          return;
        }
        if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
          if (event.altKey || event.ctrlKey || event.metaKey) return;
          if (isTypingTarget(target)) return;
          if (target && target.closest && target.closest('[data-oc-local-keys]')) return;
          if (photos.length < 2) return;
          event.preventDefault();
          event.stopPropagation();
          stepPhoto(event.key === 'ArrowRight' ? 1 : -1);
        }
      }
      window.addEventListener('keydown', onKeyDown, true);
      return function () { window.removeEventListener('keydown', onKeyDown, true); };
    }, [activeKey, phase, card, photoIndex, lightbox, busy, stack, compareCount, activeConfig]);

    function onBackdropMouseDown(event) {
      backdropDownRef.current = event.target === event.currentTarget;
    }
    function onBackdropClick(event) {
      if (event.target === event.currentTarget && backdropDownRef.current) props.onRequestClose();
      backdropDownRef.current = false;
    }

    var hasCard = phase === 'ready' && !!card;
    var obj = hasCard ? (card.object || {}) : {};
    var heading = hasCard ? (obj.title || 'Объявление без заголовка') : 'Карточка объекта';
    var eyebrow = hasCard
      ? 'Карточка объекта · ' + CU.sourceName(obj.source_code) + ' · ' + CU.propertyTypeLabel(obj.property_type)
      : (phase === 'error' ? 'Карточка объекта · ошибка загрузки' : 'Карточка объекта');
    var actuality = hasCard ? CU.actualityMeta(card.actuality, obj.is_active) : null;
    var lightboxOpen = !!lightbox;

    var bodyNode;
    if (phase === 'loading') {
      bodyNode = h(CardSkeleton, null);
    } else if (phase === 'error') {
      bodyNode = h(LoadErrorState, { error: loadError, onRetry: retryLoad, onClose: props.onRequestClose });
    } else if (hasCard) {
      bodyNode = h(
        React.Fragment,
        null,
        h(
          'section',
          { className: 'oc-section oc-section--hero', 'data-oc-section': 'main', 'aria-labelledby': 'oc-sec-main' },
          h('h3', { className: 'oc-sr', id: 'oc-sec-main' }, 'Основная информация'),
          h(
            'div',
            { className: 'oc-hero' },
            h(Gallery, {
              photos: photos,
              index: photoIndex,
              title: obj.title || 'Фотография объекта',
              policy: (card.meta && card.meta.photo_policy) || CU.DEFAULT_PHOTO_POLICY,
              failed: failedPhotos,
              onFail: failPhoto,
              onStep: function (delta) { stepPhoto(delta); },
              onSelect: selectPhotoAndOpen,
              onOpen: openLightbox
            }),
            h(Summary, { card: card })
          )
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'main-info', 'aria-labelledby': 'oc-sec-main-info' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-main-info' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('info', 18)), 'Основная информация')),
          h(FieldGrid, { fields: mainInfoFields(card) })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'actuality', 'aria-labelledby': 'oc-sec-actuality' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-actuality' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('shield-check', 18)), 'Актуальность объявления', actuality ? h('span', { className: cx('oc-badge', 'oc-badge--' + actuality.tone, 'oc-section__badge') }, actuality.short) : null)),
          h(ActualityBlock, { card: card })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'description', 'aria-labelledby': 'oc-sec-description' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-description' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('file-text', 18)), 'Описание объекта')),
          h(DescriptionBlock, { object: obj })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'characteristics', 'aria-labelledby': 'oc-sec-characteristics' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-characteristics' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('list', 18)), 'Характеристики', h('span', { className: 'oc-section__sub' }, CU.propertyTypeLabel(obj.property_type)))),
          h(CharacteristicsBlock, { object: obj }),
          h(AdditionalParamsBlock, { params: obj.additional_params || [] })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'price-history', 'aria-labelledby': 'oc-sec-price-history' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-price-history' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('trending-up', 18)), 'История цены')),
          h(PriceHistoryBlock, { card: card })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'history', 'aria-labelledby': 'oc-sec-history' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-history' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('history', 18)), 'История версий')),
          h(HistoryBlock, { card: card })
        ),
        h(
          'section',
          { className: 'oc-section', 'data-oc-section': 'duplicates', 'aria-labelledby': 'oc-sec-duplicates' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-duplicates' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('copy', 18)), 'Потенциальные дубли', h('span', { className: 'oc-count' }, String((card.duplicates || []).length)))),
          h(DuplicatesBlock, { card: card, onOpen: handleOpenDuplicate })
        ),
        h(
          'section',
          { className: 'oc-section oc-section--meta', 'data-oc-section': 'meta', 'aria-labelledby': 'oc-sec-meta' },
          h('div', { className: 'oc-section__head' }, h('h3', { className: 'oc-section__title', id: 'oc-sec-meta' }, h('span', { className: 'oc-section__icon', 'aria-hidden': 'true' }, ic('database', 18)), 'Источники и ограничения')),
          h(MetaBlock, { card: card })
        )
      );
    } else {
      bodyNode = h(CardSkeleton, null);
    }

    return h(
      'div',
      { className: 'oc-root', 'data-oc-root': 'true' },
      h(
        'div',
        {
          className: 'oc-backdrop',
            onMouseDown: onBackdropMouseDown,
            onClick: onBackdropClick,
            'data-oc-backdrop': 'true'
          },
          h(
            'div',
            {
              ref: panelRef,
              className: cx('oc-panel', lightboxOpen && 'oc-panel--hidden'),
              role: 'dialog',
              'aria-modal': 'true',
              'aria-labelledby': TITLE_ID,
              'aria-hidden': lightboxOpen ? 'true' : undefined,
              'aria-busy': phase === 'loading' || !!busy ? 'true' : 'false',
              tabIndex: -1,
              'data-oc-object-card': 'true',
              'data-oc-state': phase
            },
            h(
              'header',
              { className: 'oc-head' },
              h(
                'div',
                { className: 'oc-head__main' },
                h(
                  'div',
                  { className: 'oc-head__top' },
                  stack.length
                    ? h(
                        'button',
                        {
                          type: 'button',
                          className: 'oc-btn oc-btn--ghost oc-btn--back',
                          onClick: goBack,
                          'aria-label': 'Назад к предыдущему объекту'
                        },
                        ic('arrow-left', 16),
                        h('span', null, 'Назад')
                      )
                    : null,
                  h('div', { className: 'oc-eyebrow' }, eyebrow),
                  lightboxOpen ? null : h(
                    'button',
                    {
                      type: 'button',
                      className: 'oc-iconbtn oc-close',
                      'aria-label': 'Закрыть карточку',
                      title: 'Закрыть (Esc)',
                      onClick: props.onRequestClose
                    },
                    ic('x', 22)
                  )
                ),
                h('h2', { className: 'oc-title', id: TITLE_ID, title: heading }, heading)
              )
            ),
            h(
              'div',
              { className: 'oc-body', ref: bodyRef, 'data-oc-body': 'true' },
              bodyNode
            ),
            hasCard
              ? h(
                  'div',
                  { className: 'oc-footwrap' },
                  h(Banner, { banner: banner, onDismiss: function () { setBanner(null); } }),
                  h(Footer, {
                    card: card,
                    busy: busy,
                    compareCount: compareCount,
                    onAction: runAction,
                    onAddCompare: handleAddCompare,
                    onOpenCompare: handleOpenCompare
                  })
                )
              : null
          )
        ),
      lightboxOpen && hasCard
        ? h(Lightbox, {
            overlayRef: lightboxRef,
            photos: photos,
            index: Math.max(0, Math.min(photoIndex, photos.length - 1)),
            zoom: lightbox.zoom,
            pan: { x: lightbox.x || 0, y: lightbox.y || 0 },
            failed: failedPhotos,
            title: obj.title || 'Фотография объекта',
            onFail: failPhoto,
            onClose: closeLightbox,
            onStep: function (delta) { stepPhoto(delta); },
            onZoomDelta: adjustZoom,
            onResetZoom: resetZoom,
            onToggleZoom: toggleZoom,
            onPanChange: panTo
          })
        : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Controller: portal root, scroll lock, focus restore, ObjectCard API */
  /* ------------------------------------------------------------------ */

  var controller = {
    mounted: false,
    host: null,
    root: null,
    prevFocus: null,
    prevBodyOverflow: '',
    prevHtmlOverflow: '',
    appContent: null,
    prevAppOverflow: '',
    prevAppScrollTop: 0,
    prevAppScrollLeft: 0,
    prevWindowX: 0,
    prevWindowY: 0,
    requestSeq: 0,
    closeCallback: null
  };

  function lockPage() {
    controller.prevFocus = document.activeElement;
    controller.prevBodyOverflow = document.body.style.overflow;
    controller.prevHtmlOverflow = document.documentElement ? document.documentElement.style.overflow : '';
    controller.appContent = document.querySelector('.app-content');
    if (controller.appContent) {
      controller.prevAppOverflow = controller.appContent.style.overflow;
      controller.prevAppScrollTop = controller.appContent.scrollTop;
      controller.prevAppScrollLeft = controller.appContent.scrollLeft;
    }
    controller.prevWindowX = window.scrollX || 0;
    controller.prevWindowY = window.scrollY || 0;
    document.body.style.overflow = 'hidden';
    if (document.documentElement) document.documentElement.style.overflow = 'hidden';
    if (controller.appContent) controller.appContent.style.overflow = 'hidden';
  }

  function restoreFocusAndScroll() {
    document.body.style.overflow = controller.prevBodyOverflow || '';
    if (document.documentElement) document.documentElement.style.overflow = controller.prevHtmlOverflow || '';
    if (controller.appContent) {
      controller.appContent.style.overflow = controller.prevAppOverflow || '';
      var prevAppBehavior = controller.appContent.style.scrollBehavior;
      var prevDocBehavior = document.documentElement ? document.documentElement.style.scrollBehavior : '';
      try {
        /* В приложении у .app-content включён scroll-behavior: smooth;
           возвращаем позицию мгновенно, без анимации под закрывающейся карточкой. */
        controller.appContent.style.scrollBehavior = 'auto';
        if (document.documentElement) document.documentElement.style.scrollBehavior = 'auto';
        if (controller.appContent.scrollTop !== controller.prevAppScrollTop) controller.appContent.scrollTop = controller.prevAppScrollTop;
        if (controller.appContent.scrollLeft !== controller.prevAppScrollLeft) controller.appContent.scrollLeft = controller.prevAppScrollLeft;
      } catch (e) { /* noop */ } finally {
        controller.appContent.style.scrollBehavior = prevAppBehavior;
        if (document.documentElement) document.documentElement.style.scrollBehavior = prevDocBehavior;
      }
    }
    try {
      if ((window.scrollX || 0) !== controller.prevWindowX || (window.scrollY || 0) !== controller.prevWindowY) {
        window.scrollTo(controller.prevWindowX, controller.prevWindowY);
      }
    } catch (e) { /* noop */ }
    var prev = controller.prevFocus;
    controller.prevFocus = null;
    if (prev && prev.isConnected && typeof prev.focus === 'function') {
      try { prev.focus({ preventScroll: true }); } catch (e) { try { prev.focus(); } catch (e2) { /* noop */ } }
    }
  }

  function openCard(config) {
    if (!config || typeof config !== 'object') {
      console.warn('ObjectCard.open: ожидается объект конфигурации');
      return false;
    }
    var projectId = String(config.projectId == null ? '' : config.projectId).trim();
    var listingId = config.listingId == null ? '' : String(config.listingId).trim();
    var observationId = config.observationId == null ? '' : String(config.observationId).trim();
    if (!projectId || (!listingId && !observationId)) {
      console.warn('ObjectCard.open: нужны projectId и listingId (или observationId)');
      return false;
    }
    var normalized = Object.assign({}, config, {
      projectId: projectId,
      listingId: listingId,
      observationId: observationId
    });
    controller.requestSeq += 1;
    if (!controller.mounted) {
      lockPage();
      var host = document.createElement('div');
      host.className = 'oc-root-host';
      host.id = 'oc-root';
      document.body.appendChild(host);
      controller.host = host;
      controller.mounted = true;
      controller.closeCallback = typeof normalized.onClosed === 'function' ? normalized.onClosed : null;
      try {
        controller.root = ReactDOM.createRoot(host);
        controller.root.render(h(CardApp, {
          config: normalized,
          requestSeq: controller.requestSeq,
          onRequestClose: closeCard
        }));
      } catch (error) {
        controller.mounted = false;
        if (host.parentNode) host.parentNode.removeChild(host);
        controller.host = null;
        controller.root = null;
        restoreFocusAndScroll();
        throw error;
      }
    } else {
      if (typeof normalized.onClosed === 'function') controller.closeCallback = normalized.onClosed;
      controller.root.render(h(CardApp, {
        config: normalized,
        requestSeq: controller.requestSeq,
        onRequestClose: closeCard
      }));
    }
    return true;
  }

  function closeCard() {
    if (!controller.mounted) return false;
    var callback = controller.closeCallback;
    controller.closeCallback = null;
    var root = controller.root;
    var host = controller.host;
    controller.root = null;
    controller.host = null;
    controller.mounted = false;
    try {
      if (root) root.unmount();
    } catch (error) {
      console.error('ObjectCard: ошибка размонтирования', error);
    }
    if (host && host.parentNode) host.parentNode.removeChild(host);
    restoreFocusAndScroll();
    if (typeof callback === 'function') {
      try { callback(); } catch (error) { console.error('ObjectCard: ошибка onClosed', error); }
    }
    return true;
  }

  window.ObjectCard = {
    version: '1.0.0',
    open: openCard,
    close: closeCard,
    isOpen: function () { return controller.mounted; }
  };
})();
