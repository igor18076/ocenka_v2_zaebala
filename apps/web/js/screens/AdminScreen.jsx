/* =====================================================================
   Administration: employees, roles, licenses, subscription, usage and
   (for platform_admin) organizations + subscription management.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var TABS = [
    { value: 'members', label: 'Сотрудники' },
    { value: 'licenses', label: 'Лицензии' },
    { value: 'subscription', label: 'Подписка' },
    { value: 'usage', label: 'Потребление' },
    { value: 'import', label: 'Импорт объявлений' }
  ];

  function AdminScreen(props) {
    var state = AppStore.useAppStore();
    var me = state.me;
    var activeOrg = me && me.active_organization;
    var isPlatform = AppStore.isPlatformAdmin();
    var isAdmin = AppStore.isOrgAdmin();
    var [tab, setTab] = React.useState((props.route && props.route.parts && props.route.parts[1]) || 'members');
    var [selectedOrgId, setSelectedOrgId] = React.useState(activeOrg ? activeOrg.id : null);
    var [createOrgOpen, setCreateOrgOpen] = React.useState(false);

    Forms.useTitle('Администрирование');

    var orgsState = Forms.useAsync(
      function (signal) { return API.get('/organizations', { signal: signal, retries: 0 }); },
      []
    );
    var orgs = (orgsState.data && orgsState.data.items) || [];

    React.useEffect(function () {
      if (selectedOrgId) return;
      if (activeOrg && orgs.some(function (org) { return org.id === activeOrg.id; })) {
        setSelectedOrgId(activeOrg.id);
      } else if (orgs.length) {
        setSelectedOrgId(orgs[0].id);
      }
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [orgsState.data, activeOrg && activeOrg.id]);

    var selectedOrg = orgs.find(function (org) { return org.id === selectedOrgId; }) || (activeOrg && activeOrg.id === selectedOrgId ? activeOrg : null);

    if (!isAdmin) {
      return h(
        React.Fragment,
        null,
        h(L.PageHead, { title: 'Администрирование', subtitle: 'Управление сотрудниками, лицензиями и подпиской организации.' }),
        h(P.Card, null, h(P.EmptyState, {
          icon: 'shield-x',
          title: 'Недостаточно прав',
          text: 'Раздел доступен администратору организации (org_admin) и администратору платформы (platform_admin).',
          action: h(P.Button, { variant: 'secondary', onClick: function () { props.navigate('/projects'); } }, 'К проектам')
        }))
      );
    }

    return h(
      React.Fragment,
      null,
      h(L.PageHead, {
        title: 'Администрирование',
        subtitle: isPlatform ? 'Платформа: организации, подписка, сотрудники и лицензии.' : 'Организация: сотрудники, лицензии, подписка и потребление.',
        actions: [
          isPlatform
            ? h(P.Button, { key: 'create-org', variant: 'primary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setCreateOrgOpen(true); } }, 'Новая организация')
            : null
        ]
      }),

      orgsState.error
        ? h(P.ProblemBanner, { error: orgsState.error, title: 'Не удалось загрузить организации', onRetry: orgsState.reload })
        : null,

      h(
        'div',
        { className: 'page-toolbar' },
        orgs.length > 1
          ? h(
              'div',
              { style: { width: 320 } },
              h(P.Select, {
                id: 'admin-org',
                label: 'Организация',
                value: selectedOrgId || '',
                onChange: function (event) { setSelectedOrgId(event.target.value); },
                options: orgs.map(function (org) {
                  return { value: org.id, label: org.name + (org.status === 'suspended' ? ' (приостановлена)' : '') };
                })
              })
            )
          : selectedOrg
            ? h(
                'div',
                { className: 'row', style: { gap: 8 } },
                h(P.Icon, { name: 'building-2', size: 18, style: { color: 'var(--text-muted)' } }),
                h('strong', null, selectedOrg.name),
                h(P.Badge, { tone: selectedOrg.status === 'active' ? 'success' : 'warning', pill: true, dot: true }, U.ORG_STATUS[selectedOrg.status] || selectedOrg.status),
                selectedOrg.plan_code ? h(P.Badge, { tone: 'brand' }, selectedOrg.plan_code) : null
              )
            : null,
        selectedOrg && selectedOrg.seats != null ? h(P.Badge, { tone: 'outline' }, 'Мест: ' + selectedOrg.seats) : null
      ),

      selectedOrg
        ? h(React.Fragment, null,
            h(P.Tabs, { label: 'Разделы администрирования', value: tab, onChange: setTab, items: TABS }),
            h('div', { style: { marginTop: 16 } },
              tab === 'members'
                ? h(MembersSection, { org: selectedOrg, canManage: isAdmin })
                : tab === 'licenses'
                  ? h(LicensesSection, { org: selectedOrg, canManage: isAdmin })
                  : tab === 'subscription'
                    ? h(SubscriptionSection, { org: selectedOrg, canManage: isPlatform })
                    : tab === 'import'
                      ? h(window.ImportPanel, { canManage: isAdmin })
                      : h(UsageSection, { org: selectedOrg })
            )
          )
        : orgsState.loading
          ? h(P.Card, null, h(P.SkeletonRows, { count: 4 }))
          : h(P.Card, null, h(P.EmptyState, {
              icon: 'building-2',
              title: 'Организация не найдена',
              text: 'Сервер не вернул ни одной организации, доступной пользователю.',
              action: isPlatform ? h(P.Button, { variant: 'primary', onClick: function () { setCreateOrgOpen(true); } }, 'Создать организацию') : null
            })),

      selectedOrg
        ? h('div', { style: { marginTop: 20 }, key: 'legacy-import' },
            h(LegacyImportCard, {
              onImported: function () { if (props.onImported) props.onImported(); }
            }))
        : null,

      h(CreateOrganizationModal, {
        open: createOrgOpen,
        onClose: function () { setCreateOrgOpen(false); },
        onCreated: function (org) {
          setCreateOrgOpen(false);
          setSelectedOrgId(org.id);
          orgsState.reload();
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Импорт данных старого приложения (AC16/LA21)                        */
  /* ------------------------------------------------------------------ */

  function LegacyImportCard(props) {
    var [fileName, setFileName] = React.useState('');
    var [payload, setPayload] = React.useState(null);
    var [preview, setPreview] = React.useState(null);
    var [report, setReport] = React.useState(null);
    var [error, setError] = React.useState(null);
    var [busy, setBusy] = React.useState(false);
    var inputRef = React.useRef(null);

    function reset() {
      setFileName('');
      setPayload(null);
      setPreview(null);
      setReport(null);
      setError(null);
      if (inputRef.current) inputRef.current.value = '';
    }

    function onFile(event) {
      var file = event.target.files && event.target.files[0];
      if (!file) return;
      setFileName(file.name);
      setReport(null);
      setPreview(null);
      setError(null);
      var reader = new FileReader();
      reader.onload = function () {
        try {
          var parsed = JSON.parse(String(reader.result || ''));
          setPayload(parsed);
        } catch (parseError) {
          setError({ message: 'Файл не является корректным JSON: ' + parseError.message });
          setPayload(null);
        }
      };
      reader.onerror = function () {
        setError({ message: 'Не удалось прочитать файл.' });
      };
      reader.readAsText(file);
    }

    async function checkFile() {
      if (!payload) return;
      setBusy(true);
      setError(null);
      try {
        var result = await API.post('/legacy/import/preview', payload);
        setPreview(result);
        if (!result.valid && result.errors && result.errors.length) {
          setError({ message: result.errors.join('; ') });
        }
      } catch (apiError) {
        setError(apiError);
      } finally {
        setBusy(false);
      }
    }

    async function importFile() {
      if (!payload) return;
      setBusy(true);
      setError(null);
      try {
        var result = await API.post('/legacy/import', payload);
        setReport(result);
        window.Toast.push(
          result.created > 0 ? 'Импортировано проектов: ' + result.created + '.' : 'Импорт выполнен без новых проектов.',
          { tone: result.created > 0 ? 'success' : 'default' }
        );
        if (props.onImported) props.onImported(result);
      } catch (apiError) {
        setError(apiError);
      } finally {
        setBusy(false);
      }
    }

    var unsupported = preview && preview.unsupported
      ? Object.keys(preview.unsupported).map(function (key) { return key + ': ' + preview.unsupported[key]; }).join(', ')
      : '';

    return h(
      P.Card,
      { title: 'Импорт из старого приложения', subtitle: 'Загрузите JSON-экспорт: сначала проверка, затем импорт. Повторная загрузка того же файла не создаёт дубликатов.' },
      error
        ? h(P.ProblemBanner, { error: error, onDismiss: function () { setError(null); } })
        : null,
      h('div', { className: 'row', style: { gap: 12, alignItems: 'flex-end', flexWrap: 'wrap' } },
        h('div', { style: { minWidth: 280 } },
          h('label', { className: 'small muted', htmlFor: 'legacy-file', style: { display: 'block', marginBottom: 6 } }, 'Файл экспорта (JSON)'),
          h('input', {
            id: 'legacy-file',
            ref: inputRef,
            type: 'file',
            accept: '.json,application/json',
            onChange: onFile,
            disabled: busy,
            'data-testid': 'legacy-file'
          }),
          fileName ? h('div', { className: 'small muted', style: { marginTop: 6 } }, 'Выбран: ' + fileName) : null
        ),
        h(P.Button, { variant: 'secondary', onClick: checkFile, loading: busy, disabled: !payload }, 'Проверить'),
        h(P.Button, { variant: 'primary', onClick: importFile, loading: busy, disabled: !payload }, 'Импортировать'),
        h(P.Button, { variant: 'ghost', onClick: reset, disabled: busy }, 'Очистить')
      ),
      preview
        ? h('div', { style: { marginTop: 14 } },
            h('div', { className: 'row', style: { gap: 8, flexWrap: 'wrap' } },
              h(P.Badge, { tone: preview.valid ? 'success' : 'danger', dot: true }, preview.valid ? 'Файл корректен' : 'Есть ошибки'),
              h(P.Badge, { tone: 'outline' }, 'Схема: ' + (preview.schema || '—')),
              h(P.Badge, { tone: 'brand' }, 'Проектов: ' + preview.project_count)
            ),
            h('div', { className: 'small muted', style: { marginTop: 8 } }, 'Контрольная сумма: ' + (preview.sha256 || '—')),
            preview.conflicts && preview.conflicts.length
              ? h(P.Banner, { tone: 'warning', title: 'Конфликты кодов' }, preview.conflicts.join(', '))
              : null,
            unsupported
              ? h(P.Banner, { tone: 'info', title: 'Не переносится автоматически' }, unsupported + '. Данные останутся в исходном файле (сохраняется в хранилище).')
              : null,
            preview.documents_count > 0
              ? h(P.Banner, { tone: 'info', title: 'Документы' }, 'Файлы документов в JSON отсутствуют: метаданные сохраняются в исходном файле, фиктивные документы не создаются.')
              : null,
            preview.warnings && preview.warnings.length
              ? h('ul', { className: 'small muted', style: { marginTop: 8 } }, preview.warnings.map(function (warning, index) {
                  return h('li', { key: index }, warning);
                }))
              : null
          )
        : null,
      report
        ? h('div', { style: { marginTop: 14 } },
            h(P.Banner, { tone: report.applied ? 'success' : 'warning', title: 'Импорт завершён' },
              'Создано: ' + report.created + ', пропущено: ' + report.skipped + '.' + (report.imported_at ? ' Импорт от ' + report.imported_at + '.' : '')),
            h('div', { className: 'small muted', style: { marginTop: 8 } }, report.note || ''),
            report.projects && report.projects.length
              ? h(P.Table, {
                  caption: 'Результат импорта по проектам',
                  columns: [
                    { key: 'code', header: 'Код', width: 140 },
                    { key: 'title', header: 'Название' },
                    { key: 'status', header: 'Статус', width: 120 },
                    { key: 'reason', header: 'Комментарий', width: 260 }
                  ],
                  rows: report.projects.map(function (item) {
                    return {
                      key: item.code,
                      code: h('span', { className: 'mono' }, item.code),
                      title: item.title,
                      status: h(P.Badge, { tone: item.status === 'created' ? 'success' : 'warning', dot: true }, item.status === 'created' ? 'создан' : 'пропущен'),
                      reason: item.reason || (item.asset_id ? 'объект ' + item.asset_id : '—')
                    };
                  })
                })
              : null,
            report.source_key ? h('div', { className: 'small muted', style: { marginTop: 8 } }, 'Исходный файл: ' + report.source_key) : null
          )
        : null
    );
  }
  /* ------------------------------------------------------------------ */
  /* Members                                                            */
  /* ------------------------------------------------------------------ */

  function MembersSection(props) {
    var org = props.org;
    var [inviteOpen, setInviteOpen] = React.useState(false);
    var membersState = Forms.useAsync(
      function (signal) { return API.get('/organizations/' + org.id + '/members', { signal: signal }); },
      [org.id]
    );
    var members = (membersState.data && membersState.data.items) || [];

    var columns = [
      {
        key: 'name',
        header: 'Сотрудник',
        render: function (member) {
          return h(
            'div',
            null,
            h('div', { className: 'strong' }, member.display_name || member.email),
            h('div', { className: 'small muted mono' }, member.email || '—')
          );
        }
      },
      {
        key: 'roles',
        header: 'Роли',
        width: 260,
        render: function (member) {
          if (!member.roles || !member.roles.length) return h('span', { className: 'muted small' }, 'Без роли');
          return h(
            'div',
            { className: 'score-explanation' },
            member.roles.map(function (role) { return h(P.Badge, { key: role, tone: 'brand' }, U.ROLE_SHORT[role] || role); })
          );
        }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 130,
        render: function (member) { return h(P.StatusPill, { kind: 'member', status: member.status }); }
      },
      {
        key: 'license',
        header: 'Лицензия',
        width: 150,
        render: function (member) { return h(P.StatusPill, { kind: 'license', status: member.license_status || 'none' }); }
      },
      {
        key: 'created_at',
        header: 'Добавлен',
        width: 160,
        render: function (member) { return h('span', { className: 'small' }, U.fmtDateTime(member.created_at)); }
      }
    ];

    return h(
      P.Card,
      {
        title: 'Сотрудники организации',
        actions: props.canManage
          ? h(P.Button, { variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'user-plus', size: 15 }), onClick: function () { setInviteOpen(true); } }, 'Пригласить')
          : h(P.Badge, { tone: 'neutral' }, 'Только просмотр')
      },
      membersState.error
        ? h(P.ProblemBanner, { error: membersState.error, onRetry: membersState.reload })
        : h(P.Table, {
            caption: 'Сотрудники организации',
            columns: columns,
            rows: members,
            loading: membersState.loading,
            getRowKey: function (member) { return member.id; },
            empty: membersState.loading
              ? undefined
              : h(P.EmptyState, { icon: 'users', title: 'Сотрудников нет', text: 'Пригласите сотрудников и назначьте им роли.' })
          }),
      membersState.data && !membersState.loading
        ? h('p', { className: 'small muted', style: { marginTop: 10 } }, 'Всего сотрудников: ' + members.length + '. Доступ к рабочим местам определяется назначенными лицензиями.')
        : null,
      h(InviteMemberModal, {
        open: inviteOpen,
        orgId: org.id,
        allowPlatformAdmin: AppStore.isPlatformAdmin(),
        onClose: function () { setInviteOpen(false); },
        onCreated: function () {
          setInviteOpen(false);
          membersState.reload();
        }
      })
    );
  }

  function InviteMemberModal(props) {
    var form = Forms.useForm({
      key: 'invite-member',
      initial: { email: '', display_name: '', platform_admin: false, org_admin: false, appraiser: true, reviewer: false },
      validate: function (values) {
        var roles = ['platform_admin', 'org_admin', 'appraiser', 'reviewer'].filter(function (role) { return values[role]; });
        return Forms.collect(
          ['email', Forms.required(values.email, 'Укажите e-mail.') || (U.EMAIL_RE.test(values.email) ? '' : 'Некорректный e-mail.')],
          ['display_name', Forms.maxLen(values.display_name, 200)],
          ['roles', roles.length ? '' : 'Выберите хотя бы одну роль.']
        );
      },
      onSubmit: async function (values) {
        var roles = ['platform_admin', 'org_admin', 'appraiser', 'reviewer'].filter(function (role) { return values[role]; });
        var member = await API.post('/organizations/' + props.orgId + '/members', {
          email: values.email.trim(),
          display_name: values.display_name.trim() || undefined,
          roles: roles
        });
        window.Toast.push('Приглашение создано.', { tone: 'success' });
        form.reset();
        props.onCreated(member);
        return member;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset();
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Пригласить сотрудника',
        subtitle: 'Сотрудник получит доступ после принятия приглашения и назначения лицензии.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Пригласить')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
        : null,
      h(P.Input, {
        id: 'invite-email',
        label: 'E-mail',
        required: true,
        type: 'email',
        value: form.values.email,
        onChange: function (event) { form.setField('email', event.target.value); },
        error: form.errors.email,
        'data-autofocus': 'true'
      }),
      h(P.Input, {
        id: 'invite-name',
        label: 'ФИО',
        value: form.values.display_name,
        onChange: function (event) { form.setField('display_name', event.target.value); },
        error: form.errors.display_name,
        maxLength: 200
      }),
      h(
        P.FieldGroup,
        { label: 'Роли', hint: form.errors.roles },
        h(
          'div',
          { className: 'row', style: { gap: 16 } },
          ['appraiser', 'reviewer', 'org_admin'].concat(props.allowPlatformAdmin ? ['platform_admin'] : []).map(function (role) {
            return h(P.Checkbox, {
              key: role,
              label: U.ROLE[role],
              checked: !!form.values[role],
              onChange: function (event) { form.setField(role, event.target.checked); }
            });
          })
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Licenses                                                           */
  /* ------------------------------------------------------------------ */

  function LicensesSection(props) {
    var org = props.org;
    var [assignOpen, setAssignOpen] = React.useState(false);
    var [revokeTarget, setRevokeTarget] = React.useState(null);
    var [busyId, setBusyId] = React.useState('');
    var [actionError, setActionError] = React.useState(null);
    var licensesState = Forms.useAsync(
      function (signal) { return API.get('/organizations/' + org.id + '/licenses', { signal: signal }); },
      [org.id]
    );
    var membersState = Forms.useAsync(
      function (signal) { return API.get('/organizations/' + org.id + '/members', { signal: signal }); },
      [org.id]
    );
    var confirm = Forms.useConfirm();

    var licenses = (licensesState.data && licensesState.data.items) || [];
    var members = (membersState.data && membersState.data.items) || [];
    var membersById = {};
    members.forEach(function (member) { membersById[member.id] = member; });

    function revoke(license) {
      confirm({
        title: 'Отозвать лицензию',
        message: 'Сотрудник потеряет доступ к рабочим местам организации. Действие фиксируется в аудите.',
        confirmLabel: 'Отозвать',
        tone: 'danger'
      }).then(function (ok) {
        if (!ok) return;
        setBusyId(license.id);
        setActionError(null);
        API.del('/organizations/' + org.id + '/licenses/' + license.id)
          .then(function () {
            window.Toast.push('Лицензия отозвана.', { tone: 'success' });
            licensesState.reload();
          })
          .catch(function (error) { if (!API.isAbort(error)) setActionError(error); })
          .then(function () { setBusyId(''); });
      });
    }

    var columns = [
      {
        key: 'user',
        header: 'Сотрудник',
        render: function (license) {
          var member = membersById[license.user_id];
          return h(
            'div',
            null,
            h('div', { className: 'strong' }, member ? member.display_name || member.email : 'Пользователь ' + U.shortId(license.user_id, 8)),
            h('div', { className: 'small muted mono' }, license.user_id)
          );
        }
      },
      { key: 'status', header: 'Статус', width: 130, render: function (license) { return h(P.StatusPill, { kind: 'license', status: license.status }); } },
      { key: 'assigned_at', header: 'Назначена', width: 170, render: function (license) { return h('span', { className: 'small' }, U.fmtDateTime(license.assigned_at)); } },
      { key: 'revoked_at', header: 'Отозвана', width: 170, render: function (license) { return h('span', { className: 'small' }, license.revoked_at ? U.fmtDateTime(license.revoked_at) : '—'); } },
      {
        key: 'actions',
        header: '',
        width: 130,
        align: 'right',
        render: function (license) {
          if (!props.canManage || license.status !== 'assigned') return h('span', { className: 'small muted' }, '—');
          return h(
            P.Button,
            { variant: 'ghost', size: 'sm', loading: busyId === license.id, onClick: function () { revoke(license); } },
            'Отозвать'
          );
        }
      }
    ];

    return h(
      React.Fragment,
      null,
      confirm[0],
      h(
        P.Card,
        {
          title: 'Лицензии (именованные рабочие места)',
          actions: props.canManage
            ? h(P.Button, { variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'plus', size: 15 }), onClick: function () { setAssignOpen(true); } }, 'Назначить лицензию')
            : h(P.Badge, { tone: 'neutral' }, 'Только просмотр')
        },
        h('p', { className: 'small muted', style: { marginTop: 0 } }, 'Превышение количества мест блокируется сервером атомарно. Повторный запрос не списывает место дважды.'),
        actionError ? h('div', { style: { marginBottom: 12 } }, h(P.ProblemBanner, { error: actionError, onDismiss: function () { setActionError(null); } })) : null,
        licensesState.error
          ? h(P.ProblemBanner, { error: licensesState.error, onRetry: licensesState.reload })
          : h(P.Table, {
              caption: 'Лицензии организации',
              columns: columns,
              rows: licenses,
              loading: licensesState.loading,
              getRowKey: function (license) { return license.id; },
              empty: licensesState.loading
                ? undefined
                : h(P.EmptyState, { icon: 'badge-check', title: 'Лицензий нет', text: 'Назначьте лицензии сотрудникам, которым нужен доступ к рабочим местам.' })
            })
      ),
      h(AssignLicenseModal, {
        open: assignOpen,
        orgId: org.id,
        members: members.filter(function (member) {
          return member.status === 'active' && member.license_status !== 'assigned';
        }),
        onClose: function () { setAssignOpen(false); },
        onAssigned: function () {
          setAssignOpen(false);
          licensesState.reload();
        }
      })
    );
  }

  function AssignLicenseModal(props) {
    var options = [{ value: '', label: 'Выберите сотрудника' }].concat(
      (props.members || []).map(function (member) {
        return { value: member.id, label: (member.display_name || member.email) + ' · ' + member.email };
      })
    );
    var [userId, setUserId] = React.useState('');
    var [busy, setBusy] = React.useState(false);
    var [error, setError] = React.useState(null);
    var [fieldError, setFieldError] = React.useState('');

    React.useEffect(function () {
      if (props.open) {
        setUserId('');
        setError(null);
        setFieldError('');
      }
    }, [props.open]);

    function submit() {
      if (!userId) {
        setFieldError('Выберите сотрудника.');
        return;
      }
      setBusy(true);
      setError(null);
      API.post('/organizations/' + props.orgId + '/licenses', { user_id: userId })
        .then(function () {
          window.Toast.push('Лицензия назначена.', { tone: 'success' });
          props.onAssigned();
        })
        .catch(function (assignError) {
          if (API.isAbort(assignError)) return;
          var fields = API.fieldErrorMap(assignError);
          setFieldError(fields.user_id || '');
          setError(assignError);
        })
        .then(function () { setBusy(false); });
    }

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Назначить лицензию',
        subtitle: 'Лицензия выдаёт сотруднику рабочее место в организации.',
        onClose: busy ? undefined : props.onClose,
        busy: busy,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: busy }, 'Отмена'),
          h(P.Button, { key: 'assign', variant: 'primary', onClick: submit, loading: busy }, 'Назначить')
        ]
      },
      error ? h(P.ProblemBanner, { error: error, onDismiss: function () { setError(null); } }) : null,
      options.length > 1
        ? h(P.Select, {
            id: 'license-user',
            label: 'Сотрудник',
            required: true,
            value: userId,
            onChange: function (event) { setUserId(event.target.value); setFieldError(''); },
            error: fieldError,
            options: options,
            hint: 'В списке только активные сотрудники без лицензии.'
          })
        : h(P.Banner, { tone: 'info', title: 'Нет доступных сотрудников' }, 'Все активные сотрудники уже имеют лицензию или приглашения ещё не приняты.')
    );
  }

  /* ------------------------------------------------------------------ */
  /* Subscription                                                       */
  /* ------------------------------------------------------------------ */

  function SubscriptionSection(props) {
    var org = props.org;
    var subscriptionState = Forms.useAsync(
      function (signal) { return API.get('/organizations/' + org.id + '/subscription', { signal: signal }); },
      [org.id]
    );
    var subscription = subscriptionState.data;

    var form = Forms.useForm({
      key: 'subscription-' + org.id,
      initial: { plan_code: '', status: 'active', period_end: '' },
      validate: function () { return {}; },
      onSubmit: async function (values) {
        var payload = {};
        if (values.plan_code.trim()) payload.plan_code = values.plan_code.trim();
        if (values.status) payload.status = values.status;
        if (values.period_end) payload.period_end = U.fromDateTimeLocal(values.period_end);
        if (!Object.keys(payload).length) {
          window.Toast.push('Нет изменений для сохранения.', { tone: 'default' });
          return null;
        }
        var saved = await API.patch('/organizations/' + org.id + '/subscription', payload);
        window.Toast.push('Подписка обновлена.', { tone: 'success' });
        props.onChanged && props.onChanged();
        subscriptionState.reload();
        return saved;
      }
    });

    var initializedRef = React.useRef(false);
    React.useEffect(function () {
      if (!subscription || initializedRef.current) return;
      initializedRef.current = true;
      form.reset({
        plan_code: subscription.plan_code || '',
        status: subscription.status || 'active',
        period_end: subscription.period_end ? U.toDateTimeLocal(subscription.period_end) : ''
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [subscription]);

    if (subscriptionState.error) {
      return h(P.Card, { title: 'Подписка' }, h(P.ProblemBanner, { error: subscriptionState.error, onRetry: subscriptionState.reload }));
    }

    return h(
      P.Card,
      { title: 'Подписка и тариф' },
      subscriptionState.loading
        ? h(P.SkeletonRows, { count: 3 })
        : h(
            'div',
            { className: 'stack' },
            h(P.DetailList, {
              items: [
                { label: 'Организация', value: org.name },
                { label: 'Тариф', value: subscription.plan_code, mono: true },
                { label: 'Статус', value: h(P.StatusPill, { kind: 'subscription', status: subscription.status }) },
                { label: 'Мест', value: subscription.seats },
                { label: 'Начало периода', value: U.fmtDateTime(subscription.period_start) },
                { label: 'Окончание периода', value: U.fmtDateTime(subscription.period_end) }
              ]
            }),
            props.canManage
              ? h(
                  'form',
                  { onSubmit: form.handleSubmit, noValidate: true, style: { marginTop: 8 } },
                  h(
                    'div',
                    { className: 'stack--tight', style: { display: 'flex', flexDirection: 'column', gap: 12 } },
                    h(P.Banner, { tone: 'info' }, 'Ручное изменение тарифа и срока доступно администратору платформы и фиксируется в аудите.'),
                    form.banner
                      ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
                      : null,
                    h(
                      'div',
                      { className: 'grid-3' },
                      h(P.Input, {
                        id: 'subscription-plan',
                        label: 'Тариф (plan_code)',
                        value: form.values.plan_code,
                        onChange: function (event) { form.setField('plan_code', event.target.value); }
                      }),
                      h(P.Select, {
                        id: 'subscription-status',
                        label: 'Статус',
                        value: form.values.status,
                        onChange: function (event) { form.setField('status', event.target.value); },
                        options: Object.keys(U.SUBSCRIPTION_STATUS).map(function (status) {
                          return { value: status, label: U.SUBSCRIPTION_STATUS[status] };
                        })
                      }),
                      h(P.Input, {
                        id: 'subscription-period-end',
                        label: 'Окончание периода',
                        type: 'datetime-local',
                        value: form.values.period_end,
                        onChange: function (event) { form.setField('period_end', event.target.value); }
                      })
                    ),
                    h(Forms.FormActions, null,
                      h(P.Button, { type: 'submit', variant: 'primary', loading: form.submitting, iconLeft: h(P.Icon, { name: 'save', size: 16 }) }, 'Сохранить подписку')
                    )
                  )
                )
              : h(P.Badge, { tone: 'neutral' }, 'Изменение тарифа доступно администратору платформы')
          )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Usage                                                              */
  /* ------------------------------------------------------------------ */

  function UsageSection(props) {
    var org = props.org;
    var usageState = Forms.useAsync(
      function (signal) { return API.get('/organizations/' + org.id + '/usage', { signal: signal }); },
      [org.id]
    );
    var quotas = (usageState.data && usageState.data.quotas) || [];

    return h(
      P.Card,
      { title: 'Потребление и квоты', actions: h(P.Button, { variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: usageState.reload, loading: usageState.refreshing }, 'Обновить') },
      usageState.error
        ? h(P.ProblemBanner, { error: usageState.error, onRetry: usageState.reload })
        : usageState.loading
          ? h(P.SkeletonRows, { count: 3 })
          : quotas.length
            ? h(
                'div',
                { className: 'stack' },
                quotas.map(function (quota, index) {
                  var limit = Number(quota.limit);
                  var used = Number(quota.used) || 0;
                  var percent = limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0;
                  return h(
                    'div',
                    { key: (quota.operation || 'op') + index },
                    h(
                      'div',
                      { className: 'row row--between', style: { marginBottom: 6 } },
                      h('span', { className: 'strong' }, quota.operation || 'Операция'),
                      h(
                        'span',
                        { className: 'small muted mono' },
                        U.fmtNumber(used, 2) + ' / ' + (limit > 0 ? U.fmtNumber(limit, 2) : '∞') + (quota.reserved ? ' (резерв: ' + U.fmtNumber(quota.reserved, 2) + ')' : '')
                      )
                    ),
                    h(P.ProgressBar, { value: percent, label: percent + '% использовано', tone: percent >= 90 ? 'warning' : 'brand' })
                  );
                })
              )
            : h(P.EmptyState, { icon: 'gauge', title: 'Данных о потреблении нет', text: 'Сервер не вернул ни одной квоты для организации.' })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Create organization (platform_admin)                               */
  /* ------------------------------------------------------------------ */

  function CreateOrganizationModal(props) {
    var form = Forms.useForm({
      key: 'create-org',
      initial: { name: '', slug: '', plan_code: '' },
      validate: function (values) {
        return Forms.collect(
          ['name', Forms.required(values.name, 'Укажите название организации.') || Forms.maxLen(values.name, 200)],
          ['slug', values.slug && !/^[a-z0-9][a-z0-9-]{1,62}$/.test(values.slug) ? 'Slug: строчные латинские буквы, цифры и дефис, 2–63 символа.' : ''],
          ['plan_code', Forms.maxLen(values.plan_code, 100)]
        );
      },
      onSubmit: async function (values) {
        var payload = { name: values.name.trim() };
        if (values.slug.trim()) payload.slug = values.slug.trim();
        if (values.plan_code.trim()) payload.plan_code = values.plan_code.trim();
        var org = await API.post('/organizations', payload);
        window.Toast.push('Организация создана.', { tone: 'success' });
        form.reset();
        props.onCreated(org);
        return org;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset();
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Новая организация',
        subtitle: 'Доступно администратору платформы.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Создать')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
        : null,
      h(P.Input, {
        id: 'org-name',
        label: 'Название',
        required: true,
        value: form.values.name,
        onChange: function (event) { form.setField('name', event.target.value); },
        error: form.errors.name,
        maxLength: 200,
        'data-autofocus': 'true'
      }),
      h(P.Input, {
        id: 'org-slug',
        label: 'Slug',
        value: form.values.slug,
        onChange: function (event) { form.setField('slug', event.target.value); },
        error: form.errors.slug,
        maxLength: 63,
        hint: 'Необязательно. Используется в идентификаторах и ссылках.'
      }),
      h(P.Input, {
        id: 'org-plan',
        label: 'Тариф (plan_code)',
        value: form.values.plan_code,
        onChange: function (event) { form.setField('plan_code', event.target.value); },
        error: form.errors.plan_code,
        maxLength: 100
      })
    );
  }

  window.AdminScreen = AdminScreen;
})();
