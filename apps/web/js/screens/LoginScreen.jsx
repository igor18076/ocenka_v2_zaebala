/* =====================================================================
   Login screen — OIDC entry point.
   Shown for 401/anon and for session bootstrap failures (404/5xx).
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function LoginScreen(props) {
    var state = props.state;
    var error = state.sessionError;
    var busyState = React.useState(false);
    var busy = busyState[0];
    var setBusy = busyState[1];

    function signIn() {
      setBusy(true);
      window.location.assign(API.loginUrl);
    }

    var points = [
      'Единый вход через корпоративный OIDC, без паролей внутри приложения',
      'Данные проектов, фактов, расчётов и отчётов хранятся на сервере',
      'Все действия фиксируются в журнале аудита'
    ];

    return h(
      'div',
      { className: 'login-page' },
      h(
        'aside',
        { className: 'login-page__aside' },
        h(
          'div',
          null,
          h(
            'div',
            { className: 'login-page__brand' },
            h('img', { src: '/assets/mark.svg', alt: '', width: 42, height: 42 }),
            h('div', { className: 'login-page__brand-name' }, 'Оценка', h('span', null, ' PRO'))
          ),
          h('h1', { className: 'login-page__headline', style: { marginTop: 40 } }, 'Рабочее пространство оценщика'),
          h(
            'p',
            { className: 'login-page__lead' },
            'Проекты оценки, документы и факты, аналоги, расчёт и отчёт — в одном защищённом контуре с проверкой ревизий и аудитом.'
          )
        ),
        h(
          'ul',
          { className: 'login-page__points' },
          points.map(function (text) {
            return h('li', { key: text }, h(P.Icon, { name: 'check-circle-2', size: 17 }), h('span', null, text));
          })
        ),
        h('div', { className: 'login-page__foot' }, 'Ocenka Platform · шесть сервисов · внешнее API /api/v1')
      ),
      h(
        'main',
        { className: 'login-page__main' },
        h(
          'div',
          { className: 'login-card' },
          h('h2', { className: 'login-card__title' }, 'Вход в систему'),
          h('p', { className: 'login-card__text' }, 'Чтобы продолжить, войдите через корпоративный провайдер идентификации. Приложение получит только сессионную cookie.'),

          state.authNotice ? h(P.Banner, { tone: 'warning', title: 'Требуется повторный вход' }, state.authNotice) : null,

          error
            ? h(
                P.Banner,
                {
                  tone: 'error',
                  title: 'Не удалось проверить сессию',
                  traceId: error.traceId || ''
                },
                h(
                  'div',
                  null,
                  error.message,
                  error.status
                    ? h('div', { className: 'small', style: { marginTop: 4 } }, 'HTTP ' + error.status + (error.code ? ', код: ' + error.code : ''))
                    : null,
                  error.status === 404
                    ? h('div', { className: 'small', style: { marginTop: 6 } }, 'Эндпоинт /api/v1/me вернул 404: возможно, core API ещё не развёрнут или маршрут не проксируется Caddy.')
                    : null
                )
              )
            : null,

          h(
            P.Button,
            { variant: 'primary', size: 'lg', block: true, loading: busy, iconLeft: h(P.Icon, { name: 'log-in', size: 18 }), onClick: signIn },
            'Войти через OIDC'
          ),

          error
            ? h(
                P.Button,
                { variant: 'secondary', block: true, iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }), onClick: props.onRetry },
                'Повторить проверку сессии'
              )
            : null,

          h('div', { className: 'login-card__divider' }),
          h(
            'p',
            { className: 'login-card__hint' },
            'Откроется страница провайдера (Dex). После успешного входа вы вернётесь в приложение. Если вход не происходит, проверьте, что сервис core и OIDC доступны, и обратитесь в поддержку.'
          )
        )
      )
    );
  }

  window.LoginScreen = LoginScreen;
})();
