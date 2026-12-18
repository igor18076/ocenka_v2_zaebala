/* =====================================================================
   Market analytics v2 — reusable sortable/searchable/paginated tables.

   No "long table without pagination": every analytics table passes
   pageSize and renders pagination whenever the result spans >1 page.
   Server pagination is supported through externalPagination.
   Attached as window.AnalyticsTables.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var collator = null;
  try {
    collator = new Intl.Collator('ru', { numeric: true, sensitivity: 'base' });
  } catch (error) {
    collator = null;
  }

  /* ------------------------------------------------------------------ */
  /* Pagination                                                         */
  /* ------------------------------------------------------------------ */

  function Pagination(props) {
    var page = Math.max(1, Number(props.page) || 1);
    var pageCount = props.pageCount == null ? null : Math.max(1, Number(props.pageCount));
    var hasMore = props.hasMore;
    var prevDisabled = page <= 1 || props.disabled;
    var nextDisabled = props.disabled || (pageCount != null ? page >= pageCount : hasMore !== true);

    var showPager;
    if (pageCount != null) showPager = pageCount > 1;
    else showPager = page > 1 || hasMore === true;
    if (!showPager) return null;

    var status = 'Страница ' + page + (pageCount != null ? ' из ' + pageCount : '');
    return h('nav', { className: 'an-pager', 'aria-label': props.label || 'Постраничная навигация' },
      h(P.Button, {
        variant: 'secondary',
        size: 'sm',
        iconLeft: h(P.Icon, { name: 'chevron-left', size: 15 }),
        onClick: function () { if (!prevDisabled && props.onPageChange) props.onPageChange(page - 1); },
        disabled: prevDisabled,
        'aria-label': 'Предыдущая страница'
      }, 'Назад'),
      h('span', { className: 'an-pager__status', 'aria-live': 'polite' }, status),
      h(P.Button, {
        variant: 'secondary',
        size: 'sm',
        iconRight: h(P.Icon, { name: 'chevron-right', size: 15 }),
        onClick: function () { if (!nextDisabled && props.onPageChange) props.onPageChange(page + 1); },
        disabled: nextDisabled,
        'aria-label': 'Следующая страница'
      }, 'Вперёд')
    );
  }

  /* ------------------------------------------------------------------ */
  /* Sortable + searchable table                                        */
  /* ------------------------------------------------------------------ */

  function compareValues(a, b, column, dir) {
    if (a == null && b == null) return 0;
    if (a == null) return 1;
    if (b == null) return -1;
    var result;
    if (column && column.numeric) {
      var an = Number(a);
      var bn = Number(b);
      if (isFinite(an) && isFinite(bn)) result = an - bn;
      else result = collator ? collator.compare(String(a), String(b)) : String(a).localeCompare(String(b));
    } else if (typeof a === 'number' && typeof b === 'number') {
      result = a - b;
    } else {
      result = collator ? collator.compare(String(a), String(b)) : String(a).localeCompare(String(b));
    }
    return dir === 'desc' ? -result : result;
  }

  function DataTable(props) {
    var columns = Array.isArray(props.columns) ? props.columns : [];
    var rows = Array.isArray(props.rows) ? props.rows : [];
    var pageSize = Math.max(1, props.pageSize || 10);
    var external = props.externalPagination || null;
    var queryState = React.useState('');
    var query = queryState[0];
    var setQuery = queryState[1];
    var sortState = React.useState(function () {
      if (props.initialSort && props.initialSort.key) {
        return { key: props.initialSort.key, dir: props.initialSort.dir === 'desc' ? 'desc' : 'asc' };
      }
      return null;
    });
    var sort = sortState[0];
    var setSort = sortState[1];
    var pageState = React.useState(1);
    var page = pageState[0];
    var setPage = pageState[1];
    var searchId = React.useId ? React.useId() : null;

    var queryNorm = String(query || '').trim().toLowerCase();
    var filtered = rows;
    if (queryNorm && typeof props.searchText === 'function') {
      filtered = rows.filter(function (row) {
        return String(props.searchText(row) || '').toLowerCase().indexOf(queryNorm) !== -1;
      });
    }

    var sortColumn = null;
    if (sort) {
      for (var ci = 0; ci < columns.length; ci += 1) {
        if (columns[ci].key === sort.key) { sortColumn = columns[ci]; break; }
      }
    }
    var sorted = filtered;
    if (sort && sortColumn && sortColumn.sortable !== false) {
      var indexed = filtered.map(function (row, index) {
        var value = typeof sortColumn.sortValue === 'function'
          ? sortColumn.sortValue(row)
          : (sortColumn.getValue ? sortColumn.getValue(row) : row[sortColumn.key]);
        return { row: row, index: index, value: value };
      });
      indexed.sort(function (a, b) {
        var result = compareValues(a.value, b.value, sortColumn, sort.dir);
        return result !== 0 ? result : a.index - b.index;
      });
      sorted = indexed.map(function (item) { return item.row; });
    }

    var pages = Math.max(1, Math.ceil(sorted.length / pageSize));
    var currentPage = external ? Math.max(1, Number(external.page) || 1) : Math.min(Math.max(1, page), pages);
    var visible;
    if (external) {
      visible = sorted.slice(0, pageSize);
    } else {
      var start = (currentPage - 1) * pageSize;
      visible = sorted.slice(start, start + pageSize);
    }

    function notifyInteraction() {
      if (external && typeof external.onInteraction === 'function') external.onInteraction();
    }
    function handleQueryChange(event) {
      setQuery(event.target.value);
      setPage(1);
      notifyInteraction();
    }
    function clearQuery() {
      setQuery('');
      setPage(1);
      notifyInteraction();
    }
    function toggleSort(column) {
      if (!column || column.sortable === false) return;
      setSort(function (previous) {
        if (previous && previous.key === column.key) {
          return { key: column.key, dir: previous.dir === 'asc' ? 'desc' : 'asc' };
        }
        var defaultDir = column.defaultDir || (column.numeric ? 'desc' : 'asc');
        return { key: column.key, dir: defaultDir };
      });
      setPage(1);
      notifyInteraction();
    }

    var pager = null;
    if (external) {
      pager = h(Pagination, {
        page: currentPage,
        pageCount: external.pageCount,
        hasMore: external.hasMore,
        onPageChange: external.onPageChange,
        label: props.paginationLabel || 'Страницы таблицы',
        disabled: external.disabled
      });
    } else if (sorted.length > 0) {
      pager = h(Pagination, {
        page: currentPage,
        pageCount: pages,
        onPageChange: function (next) { setPage(next); },
        label: props.paginationLabel || 'Страницы таблицы'
      });
    }

    var summaryParts = [];
    if (!sorted.length) {
      summaryParts.push(queryNorm && rows.length ? 'Ничего не найдено' : 'Строк нет');
    } else if (queryNorm) {
      summaryParts.push('Найдено: ' + sorted.length + ' из ' + rows.length);
      if (!external) summaryParts.push('показано ' + ((currentPage - 1) * pageSize + 1) + '–' + ((currentPage - 1) * pageSize + visible.length));
    } else if (external) {
      var totalKnown = external.total != null;
      if (totalKnown) {
        var firstRow = (currentPage - 1) * pageSize + 1;
        var lastRow = firstRow + visible.length - 1;
        summaryParts.push('Строки ' + firstRow + '–' + Math.max(firstRow, lastRow) + ' из ' + external.total);
      } else {
        summaryParts.push('Строк на странице: ' + visible.length);
      }
    } else {
      summaryParts.push('Показано ' + ((currentPage - 1) * pageSize + 1) + '–' + ((currentPage - 1) * pageSize + visible.length) + ' из ' + sorted.length);
    }

    var emptyNode;
    if (!visible.length) {
      if (queryNorm && rows.length) {
        emptyNode = h(P.EmptyState, {
          icon: 'search',
          title: 'Ничего не найдено',
          text: 'Попробуйте изменить поисковый запрос.',
          action: h(P.Button, { variant: 'secondary', size: 'sm', onClick: clearQuery }, 'Очистить поиск')
        });
      } else {
        emptyNode = props.empty || h(P.EmptyState, { icon: 'inbox', title: 'Нет данных', text: 'Список пока пуст.' });
      }
    }

    var headCells = columns.map(function (column) {
      var activeSort = sort && sort.key === column.key;
      var ariaSort;
      if (activeSort) ariaSort = sort.dir === 'desc' ? 'descending' : 'ascending';
      var alignRight = column.align === 'right';
      var content;
      if (column.sortable === false) {
        content = column.header;
      } else {
        var iconName = activeSort ? (sort.dir === 'desc' ? 'arrow-down' : 'arrow-up') : 'arrow-up-down';
        content = h('button', {
          type: 'button',
          className: 'an-sort' + (activeSort ? ' an-sort--active' : '') + (alignRight ? ' an-sort--right' : ''),
          onClick: function () { toggleSort(column); },
          title: 'Сортировать по колонке «' + String(column.header || '') + '»'
        },
          h('span', null, column.header),
          h(P.Icon, { name: iconName, size: 13 })
        );
      }
      return h('th', {
        key: column.key,
        scope: 'col',
        style: { textAlign: column.align || 'left', width: column.width },
        'aria-sort': ariaSort
      }, content);
    });

    var bodyRows = visible.length
      ? visible.map(function (row, index) {
        var key = typeof props.getRowKey === 'function' ? props.getRowKey(row, index) : (row.id != null ? row.id : index);
        var cls = props.rowClassName ? props.rowClassName(row) : '';
        return h('tr', { key: key, className: cls || undefined }, columns.map(function (column) {
          return h('td', {
            key: column.key,
            style: { textAlign: column.align || 'left' },
            className: column.cellClassName || undefined
          }, column.render ? column.render(row, index, visible) : row[column.key]);
        }));
      })
      : h('tr', null, h('td', { colSpan: columns.length || 1 }, emptyNode));

    var showSearch = typeof props.searchText === 'function';
    var toolbar = (showSearch || external && external.note) ? h('div', { className: 'an-table__toolbar' },
      showSearch ? h('div', { className: 'an-table__search' },
        h(P.Input, {
          id: searchId ? 'an-search-' + String(searchId).replace(/[^a-zA-Z0-9_-]/g, '') : undefined,
          type: 'search',
          value: query,
          onChange: handleQueryChange,
          placeholder: props.searchPlaceholder || 'Поиск по таблице',
          'aria-label': props.searchLabel || props.searchPlaceholder || 'Поиск по таблице',
          prefix: h(P.Icon, { name: 'search', size: 16 }),
          autoComplete: 'off'
        })
      ) : null,
      h('div', { className: 'an-table__meta small muted', role: 'status', 'aria-live': 'polite' }, summaryParts.join(' · '))
    ) : null;

    var externalNote = external && external.note
      ? h('p', { className: 'an-table__note small muted' }, external.note)
      : null;

    return h('div', { className: 'an-table' },
      toolbar,
      externalNote,
      h('div', {
        className: 'ock-table-wrap an-table__wrap',
        tabIndex: 0,
        role: 'region',
        'aria-label': props.ariaLabel || props.caption || 'Таблица данных'
      },
        h('table', {
          className: 'ock-table ock-table--num an-table__table',
          style: props.minWidth ? { minWidth: props.minWidth + 'px' } : undefined
        },
          props.caption ? h('caption', { className: 'visually-hidden' }, props.caption) : null,
          h('thead', null, h('tr', null, headCells)),
          h('tbody', null, bodyRows)
        )
      ),
      pager ? h('div', { className: 'an-table__foot' },
        h('span', { className: 'an-table__foot-note small muted' }, props.footNote || ''),
        pager
      ) : null
    );
  }

  window.AnalyticsTables = {
    DataTable: DataTable,
    Pagination: Pagination
  };
})();
