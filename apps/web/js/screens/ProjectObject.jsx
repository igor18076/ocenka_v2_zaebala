/* =====================================================================
   Object tab: object characteristics + documents + facts in one place.
   Legacy routes /documents and /evidence remain available directly.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var KIND_LABEL = {
    apartment: 'Квартира', room: 'Комната', house: 'Дом / дача', land: 'Земельный участок',
    commercial: 'Коммерческая недвижимость', garage: 'Гараж / машиноместо',
    parking: 'Парковка', other: 'Другое'
  };

  var ATTR_LABELS = {
    'Жилая площадь': 'Жилая площадь, м²', 'Площадь кухни': 'Площадь кухни, м²',
    'Площадь участка': 'Площадь участка, м²', 'Тип дома': 'Тип дома',
    'Ремонт': 'Ремонт', 'Вид объекта': 'Сегмент рынка', 'Срок сдачи': 'Срок сдачи',
    'Название ЖК': 'Жилой комплекс', 'Коммуникации': 'Коммуникации',
    'Категория земли': 'Категория земли', 'Разрешённое использование': 'Разрешённое использование',
    'Назначение': 'Назначение', 'Тип помещения': 'Тип помещения',
    'Тип объекта': 'Тип объекта', 'Материал': 'Материал', 'Этаж': 'Этаж',
    'Этажей в доме': 'Этажей в доме', 'Количество комнат': 'Количество комнат',
    'Площадь': 'Площадь, м²', 'Площадь комнаты': 'Площадь комнаты, м²'
  };

  function fmt(v) {
    if (v == null || v === '') return '—';
    return String(v);
  }

  function ProjectObject(props) {
    var project = props.project;
    var projectId = props.projectId;
    var [tab, setTab] = React.useState('characteristics');
    var assetsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/assets', { signal: signal }); },
      [projectId, project.revision]
    );
    var items = (assetsState.data && assetsState.data.items) || [];
    var asset = items[0] || null;
    var attrs = (asset && asset.attributes) || {};
    var attrKeys = Object.keys(attrs).filter(function (k) {
      return attrs[k] != null && String(attrs[k]).trim() !== '';
    });

    function subTab(value, label) {
      return h('button', {
        key: value, type: 'button', role: 'tab',
        'aria-selected': tab === value ? 'true' : 'false',
        className: 'ock-tabs__tab' + (tab === value ? ' is-active' : ''),
        onClick: function () { setTab(value); }
      }, label);
    }

    var characteristics = h(
      'div',
      { className: 'stack' },
      !assetsState.loading && !asset
        ? h(P.EmptyState, {
            icon: 'building-2', title: 'Объект оценки не заполнен',
            text: 'Добавьте характеристики объекта оценки — они нужны для поиска аналогов и расчёта.',
            action: h(P.Button, { variant: 'primary', onClick: function () { props.navigate('/projects/' + projectId); } }, 'Перейти в обзор проекта')
          })
        : null,
      asset
        ? h(P.Card, {
            title: 'Характеристики объекта оценки',
            subtitle: 'Данные карточки объекта используются как subject для поиска аналогов и как вход расчёта.',
            actions: h(P.Button, {
              variant: 'secondary', size: 'sm',
              onClick: function () { props.navigate('/projects/' + projectId); },
              iconLeft: h(P.Icon, { name: 'pencil', size: 14 })
            }, 'Редактировать в Обзоре')
          },
          h(P.DetailList, {
            items: [
              { label: 'Категория', value: KIND_LABEL[asset.kind] || fmt(asset.kind) },
              { label: 'Адрес', value: fmt(asset.address) },
              { label: 'Регион', value: fmt(asset.region) },
              { label: 'Город', value: fmt(asset.city) },
              { label: 'Площадь, м²', value: fmt(asset.area_m2) },
              { label: 'Этажей', value: fmt(asset.floors) },
              { label: 'Год постройки', value: fmt(asset.year_built) },
              { label: 'Стены', value: fmt(asset.walls) },
              { label: 'Состояние', value: fmt(asset.condition) },
              { label: 'Кадастровый номер', value: fmt(asset.cadastral_no) },
              { label: 'Координаты', value: asset.lat != null && asset.lon != null ? asset.lat + ', ' + asset.lon : 'не указаны' }
            ]
          }),
          attrKeys.length
            ? h('div', { style: { marginTop: 14 } },
                h('h3', { className: 'ock-card__title', style: { marginBottom: 8 } }, 'Дополнительные характеристики'),
                h(P.DetailList, {
                  items: attrKeys.map(function (k) { return { label: ATTR_LABELS[k] || k, value: fmt(attrs[k]) }; })
                }))
            : null
        )
        : null,
      h(P.Card, { title: 'Фотографии и документы' },
        h('p', { className: 'small muted', style: { marginTop: 0 } },
          'Фотографии объекта оценки и документы доступны в подразделах «Документы» и «Факты». Фото объявлений-аналогов открываются в карточке объекта (галерея).'),
        h('div', { className: 'row', style: { gap: 8, flexWrap: 'wrap' } },
          h(P.Button, { variant: 'secondary', size: 'sm', onClick: function () { setTab('documents'); } }, 'Документы'),
          h(P.Button, { variant: 'secondary', size: 'sm', onClick: function () { setTab('evidence'); } }, 'Факты'),
          h(P.Button, { variant: 'secondary', size: 'sm', onClick: function () { props.navigate('/projects/' + projectId + '/search'); } }, 'Перейти к поиску аналогов')
        )
      )
    );

    return h(
      'div',
      { className: 'stack' },
      h('div', { className: 'row', style: { alignItems: 'center', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap' } },
        h(P.Tabs, {
          label: 'Подразделы объекта оценки',
          value: tab,
          onChange: setTab,
          items: [
            { value: 'characteristics', label: 'Характеристики' },
            { value: 'documents', label: 'Документы' },
            { value: 'evidence', label: 'Факты' }
          ]
        })
      ),
      tab === 'characteristics' ? characteristics : null,
      tab === 'documents' && window.ProjectDocuments ? h(window.ProjectDocuments, props) : null,
      tab === 'evidence' && window.ProjectEvidence ? h(window.ProjectEvidence, props) : null
    );
  }

  window.ProjectObject = ProjectObject;
})();
