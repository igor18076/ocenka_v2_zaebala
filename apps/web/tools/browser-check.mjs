// Проверка frontend в настоящем браузере (Chrome/Edge, headless).
//
// Запуск: node apps/web/tools/browser-check.mjs --password <dev-пароль>
// Требует запущенное окружение (http://localhost:8080) и установленный
// puppeteer-core (npm install --no-save puppeteer-core@23).
//
// Что проверяет:
//  - вход через Dex (реальная форма OIDC, без подмены cookie);
//  - приложение рендерится (нет boot-error, нет ошибок в консоли);
//  - ключевые экраны открываются по hash-маршрутам и содержат ожидаемые блоки;
//  - переход в проект и его вкладки.
// Результат: .cache/ui/browser-report.json + скриншоты .cache/ui/*.png
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..', '..');

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
}

const base = arg('base', 'http://localhost:8080');
const email = arg('email', 'appraiser@ocenka.local');
const password = arg('password', '');
const outDir = resolve(repoRoot, arg('out', '.cache/ui'));
const chromePath = arg(
  'chrome',
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe'
);

if (!password) {
  console.error('нужен --password (OIDC_DEV_USER_PASSWORD из .env)');
  process.exit(2);
}
mkdirSync(outDir, { recursive: true });

const puppeteer = (await import('puppeteer-core')).default;

const report = { started_at: new Date().toISOString(), base, checks: [], console_errors: [], http_errors: [], failed_requests: [], screenshots: [] };

function check(name, ok, detail) {
  report.checks.push({ name, ok: !!ok, detail: detail === undefined ? '' : String(detail) });
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + detail : ''}`);
}

const browser = await puppeteer.launch({
  executablePath: chromePath,
  headless: 'new',
  args: ['--no-sandbox', '--disable-dev-shm-usage', '--window-size=1440,900']
});
const page = await browser.newPage();
await page.setViewport({ width: 1440, height: 900 });

let signedIn = false;
page.on('console', (msg) => {
  if (msg.type() !== 'error') return;
  const text = msg.text().slice(0, 500);
  // «Failed to load resource» дублирует сетевые ответы — их учитываем отдельно.
  if (/Failed to load resource/i.test(text)) return;
  report.console_errors.push(text);
});
page.on('response', (res) => {
  const status = res.status();
  if (status < 400) return;
  const url = res.url();
  // 401 до входа — ожидаемая проверка сессии SPA.
  if (status === 401 && !signedIn) return;
  report.http_errors.push({ status, url: url.replace(base, '') });
});
page.on('pageerror', (err) => report.console_errors.push('pageerror: ' + String(err).slice(0, 500)));
page.on('requestfailed', (req) => {
  const reason = req.failure()?.errorText || '';
  // ERR_ABORTED — это отмена незавершённого запроса при переходе между
  // экранами (AbortController), а не сетевая ошибка.
  if (/ERR_ABORTED/.test(reason)) return;
  report.failed_requests.push(`${req.method()} ${req.url()} — ${reason}`);
});

async function shot(name) {
  const path = join(outDir, `${name}.png`);
  await page.screenshot({ path, fullPage: false });
  report.screenshots.push(path);
}

try {
  await page.goto(base + '/', { waitUntil: 'networkidle2', timeout: 30000 });
  check('страница отдаётся', (await page.title()).length > 0, await page.title());

  // --- вход через Dex -----------------------------------------------------
  // Страница входа SPA: нажимаем «Войти через OIDC» — это реальный переход на
  // /api/v1/auth/login, который уводит в Dex.
  const signInClicked = await page.evaluate(() => {
    const candidates = Array.from(document.querySelectorAll('button, a'));
    const btn = candidates.find((el) => /войти/i.test(el.innerText || ''));
    if (!btn) return false;
    btn.click();
    return true;
  });
  if (signInClicked) {
    await page.waitForNavigation({ waitUntil: 'networkidle2', timeout: 30000 }).catch(() => null);
    await page.waitForFunction(() => location.href.includes('/dex/') || !!document.querySelector('input[type="password"]'), { timeout: 15000 }).catch(() => null);
  }
  check('переход на провайдера входа', page.url().includes('/dex/'), page.url());

  if (page.url().includes('/dex/')) {
    await page.waitForSelector('input[name="login"], #login', { timeout: 15000 });
    const loginSelector = (await page.$('input[name="login"]')) ? 'input[name="login"]' : '#login';
    await page.click(loginSelector, { clickCount: 3 });
    await page.type(loginSelector, email, { delay: 10 });
    const pwdSelector = (await page.$('input[name="password"]')) ? 'input[name="password"]' : '#password';
    await page.click(pwdSelector, { clickCount: 3 });
    await page.type(pwdSelector, password, { delay: 10 });
    await shot('01-login');
    await Promise.all([
      page.waitForNavigation({ waitUntil: 'networkidle2', timeout: 30000 }).catch(() => null),
      page.click('button[type="submit"], #submit')
    ]);
  }
  signedIn = !page.url().includes('/dex/');
  check('после входа вернулись в приложение', signedIn, page.url());

  await page.waitForFunction(
    () => document.querySelector('#app') && document.querySelector('#app').childElementCount > 0,
    { timeout: 30000 }
  );
  await new Promise((r) => setTimeout(r, 1200));
  const bootError = await page.evaluate(() => document.body.innerText.includes('Приложение не удалось запустить'));
  check('нет boot-ошибки', !bootError);
  const nav = await page.evaluate(() => ({
    sidebar: !!document.querySelector('aside.app-sidebar'),
    links: Array.from(document.querySelectorAll('aside.app-sidebar a, aside.app-sidebar [role="link"], aside.app-sidebar button'))
      .map((el) => (el.innerText || '').trim()).filter(Boolean),
    admin: Array.from(document.querySelectorAll('aside.app-sidebar *')).some((el) => /Администрирование/.test(el.textContent || ''))
  }));
  check('сайдбар отрисован', nav.sidebar, `пунктов=${nav.links.length}`);
  check('в навигации есть Проекты, Аналитика и Аудит',
    /Проекты/.test(nav.links.join('|')) && /Аналитика/.test(nav.links.join('|')) && /Аудит/.test(nav.links.join('|')),
    nav.links.join(', '));
  const navHasAdmin = nav.admin;
  await shot('02-app');

  // --- онбординг (CORE-16 / INT-06) --------------------------------------
  const tourVisible = await page.evaluate(() => {
    const dlg = document.querySelector('[role="dialog"][aria-label="Тур по платформе"]');
    return !!dlg && /Шаг 1 из 10/.test(dlg.innerText || '');
  });
  check('онбординг показан при первом входе', tourVisible);

  if (tourVisible) {
    const steps = [];
    for (let i = 0; i < 9; i += 1) {
      const info = await page.evaluate(() => {
        const dlg = document.querySelector('[role="dialog"][aria-label="Тур по платформе"]');
        const text = dlg ? dlg.innerText : '';
        const next = Array.from(dlg.querySelectorAll('button')).find((b) => /Далее/.test(b.innerText || ''));
        if (next) next.click();
        return text.replace(/\s+/g, ' ').slice(0, 60);
      });
      steps.push(info);
      await new Promise((r) => setTimeout(r, 250));
    }
    const finished = await page.evaluate(() => {
      const dlg = document.querySelector('[role="dialog"][aria-label="Тур по платформе"]');
      const last = dlg ? dlg.innerText : '';
      const button = dlg && Array.from(dlg.querySelectorAll('button')).find((b) => /Начать работу/.test(b.innerText || ''));
      if (button) button.click();
      return last.replace(/\s+/g, ' ').slice(0, 60);
    });
    steps.push(finished);
    await new Promise((r) => setTimeout(r, 400));
    const after = await page.evaluate(() => ({
      closed: !document.querySelector('[role="dialog"][aria-label="Тур по платформе"]'),
      saved: !!window.localStorage.getItem('ocenka.onboarding.v1')
    }));
    check('онбординг проходит 10 шагов', steps.length === 10 && /Шаг 10 из 10/.test(steps[9]), steps[9]);
    check('онбординг закрывается и запоминается', after.closed && after.saved, JSON.stringify(after));
    await shot('05-onboarding');
    // Повторное открытие из меню пользователя.
    const reopened = await page.evaluate(() => {
      const menuButtons = Array.from(document.querySelectorAll('button'));
      const menu = menuButtons.find((b) => /appraiser|Оценщик/i.test(b.innerText || ''));
      if (menu) menu.click();
      return new Promise((resolve) => {
        setTimeout(() => {
          const item = Array.from(document.querySelectorAll('button')).find((b) => /Тур по платформе/.test(b.innerText || ''));
          if (item) item.click();
          setTimeout(() => resolve(!!document.querySelector('[role="dialog"][aria-label="Тур по платформе"]')), 400);
        }, 300);
      });
    });
    check('тур открывается заново из меню', reopened);
    if (reopened) {
      await page.evaluate(() => {
        const dlg = document.querySelector('[role="dialog"][aria-label="Тур по платформе"]');
        const close = dlg && Array.from(dlg.querySelectorAll('button')).find((b) => /Закрыть|Пропустить/.test(b.innerText || ''));
        if (close) close.click();
      });
      await new Promise((r) => setTimeout(r, 300));
    }
  }

  // --- экраны -------------------------------------------------------------
  // Маршруты фронтенда: /projects, /projects/{id}, /audit, /admin (для org_admin).
  const screens = [
    ['#/projects', 'Проекты', ['проект']],
    ['#/analytics', 'Аналитика рынка', ['аналитик', 'район', 'медиан']],
    ['#/audit', 'Аудит и уведомления', ['аудит', 'событ', 'уведомл']]
  ];
  if (navHasAdmin) screens.push(['#/admin', 'Администрирование', ['организац', 'сотрудник', 'лиценз']]);
  for (const [hash, name, needles] of screens) {
    await page.evaluate((h) => { window.location.hash = h; }, hash);
    await new Promise((r) => setTimeout(r, 1500));
    const text = await page.evaluate(() => document.body.innerText.slice(0, 4000));
    const hasAny = needles.some((n) => text.toLowerCase().includes(n.toLowerCase()));
    check(`экран ${name} содержит ожидаемые данные`, hasAny, text.slice(0, 120).replace(/\s+/g, ' '));
    await shot(`screen-${hash.replace(/[#/]/g, '') || 'root'}`);
  }

  // --- профиль: сохранение через UI (CORE-15) ----------------------------
  await page.evaluate(() => { window.location.hash = '#/profile'; });
  await new Promise((r) => setTimeout(r, 1500));
  const profile = await page.evaluate(() => ({
    hasName: !!document.querySelector('#profile-full-name'),
    hasFormat: !!document.querySelector('#profile-format'),
    hasSave: Array.from(document.querySelectorAll('button')).some((b) => /Сохранить/.test(b.innerText || ''))
  }));
  check('экран профиля отрисован', profile.hasName && profile.hasFormat && profile.hasSave,
    JSON.stringify(profile));
  if (profile.hasName) {
    await page.click('#profile-full-name', { clickCount: 3 });
    await page.type('#profile-full-name', 'Проверка UI ' + new Date().toISOString().slice(0, 19), { delay: 5 });
    await page.evaluate(() => {
      const save = Array.from(document.querySelectorAll('button')).find((b) => /^Сохранить$/.test((b.innerText || '').trim()));
      if (save) save.click();
    });
    await new Promise((r) => setTimeout(r, 1200));
    const savedText = await page.evaluate(() => document.body.innerText);
    check('профиль сохраняется через UI', /Настройки сохранены/.test(savedText), savedText.slice(0, 80).replace(/\s+/g, ' '));
    await shot('04-profile');
  }

  // --- контекстные подсказки по экранам (INT-06) -------------------------
  await page.evaluate(() => { window.location.hash = '#/analytics'; });
  await new Promise((r) => setTimeout(r, 900));
  const helpOpened = await page.evaluate(() => {
    const button = document.querySelector('[aria-label="Подсказка по экрану"]');
    if (!button) return false;
    button.click();
    return true;
  });
  await new Promise((r) => setTimeout(r, 400));
  const helpText = await page.evaluate(() => {
    const dialog = document.querySelector('[role="dialog"][aria-label="Подсказка"]');
    return dialog ? dialog.innerText.replace(/\s+/g, ' ') : '';
  });
  check('подсказка по экрану открывается', helpOpened && /витрин/i.test(helpText), helpText.slice(0, 120));
  await page.evaluate(() => {
    const dialog = document.querySelector('[role="dialog"][aria-label="Подсказка"]');
    const button = dialog && Array.from(dialog.querySelectorAll('button')).find((b) => /Понятно/.test(b.innerText || ''));
    if (button) button.click();
  });
  await new Promise((r) => setTimeout(r, 300));

  // --- поиск по проектам и создание через UI (CTL-03/CTL-05) --------------
  await page.evaluate(() => { window.location.hash = '#/projects'; });
  await new Promise((r) => setTimeout(r, 1500));
  const searchSelector = 'input[placeholder="Название или код проекта"]';
  const hasSearch = await page.$(searchSelector);
  if (hasSearch) {
    const beforeRows = await page.evaluate(() => document.querySelectorAll('table tbody tr').length);
    await page.click(searchSelector, { clickCount: 3 });
    await page.type(searchSelector, 'ZZZ-НЕТ-ТАКОГО-ПРОЕКТА', { delay: 10 });
    await new Promise((r) => setTimeout(r, 1200));
    const afterRows = await page.evaluate(() => document.querySelectorAll('table tbody tr').length);
    const emptyShown = await page.evaluate(() => /ничего не найдено|Нет данных|Список пока пуст/i.test(document.body.innerText));
    check('поиск по проектам фильтрует список', afterRows === 0 || emptyShown,
      `строк ${beforeRows} -> ${afterRows}`);
    await page.click(searchSelector, { clickCount: 3 });
    await page.keyboard.press('Backspace');
    await new Promise((r) => setTimeout(r, 900));
  } else {
    check('поиск по проектам фильтрует список', false, 'поле поиска не найдено');
  }

  // Создание проекта через модалку.
  const uniqueTitle = 'UI-приёмка ' + new Date().toISOString().slice(11, 19);
  const openedCreate = await page.evaluate(() => {
    const btn = Array.from(document.querySelectorAll('button')).find((b) => /Новый проект/.test(b.innerText || ''));
    if (!btn) return false;
    btn.click();
    return true;
  });
  let createdProject = false;
  let projectRenamed = false;
  if (openedCreate) {
    await page.waitForSelector('#project-title', { timeout: 10000 });
    await page.type('#project-title', uniqueTitle, { delay: 10 });
    await page.evaluate(() => {
      // Кнопка submit — в футере модалки; в шапке есть одноимённая кнопка,
      // которая просто открывает модалку, поэтому ищем внутри dialog.
      const dialog = document.querySelector('[role="dialog"]') || document;
      const btn = Array.from(dialog.querySelectorAll('button')).find((b) => /^Создать проект$/.test((b.innerText || '').trim()));
      if (btn) btn.click();
    });
    await new Promise((r) => setTimeout(r, 2000));
    // Проверяем результат через список: ищем созданный проект по названию.
    await page.evaluate(() => { window.location.hash = '#/projects'; });
    await new Promise((r) => setTimeout(r, 1200));
    const searchInput = await page.$(searchSelector);
    if (searchInput) {
      await page.click(searchSelector, { clickCount: 3 });
      await page.keyboard.press('Backspace');
      await page.type(searchSelector, uniqueTitle, { delay: 8 });
      await new Promise((r) => setTimeout(r, 1500));
      createdProject = await page.evaluate((title) => document.body.innerText.includes(title), uniqueTitle);
      await page.click(searchSelector, { clickCount: 3 });
      await page.keyboard.press('Backspace');
      await new Promise((r) => setTimeout(r, 800));
    }
    if (!createdProject) {
      await page.keyboard.press('Escape');
      await new Promise((r) => setTimeout(r, 400));
    }
  }
  check('создание проекта через UI', createdProject, uniqueTitle);
  await shot('06-project-created');

  // --- загрузка документа через UI (CTL-11/документы) ---------------------
  let documentUploaded = false;
  if (createdProject) {
    const openedRow = await page.evaluate((title) => {
      const rows = Array.from(document.querySelectorAll('table tbody tr'));
      const row = rows.find((r) => (r.innerText || '').includes(title));
      if (!row) return false;
      const cell = row.querySelector('a, button') || row;
      cell.click();
      return true;
    }, uniqueTitle);
    await new Promise((r) => setTimeout(r, 1500));
    if (openedRow) {
      await page.evaluate(() => {
        const tab = Array.from(document.querySelectorAll('button, a, [role="tab"]'))
          .find((el) => (el.innerText || '').trim() === 'Документы');
        if (tab) tab.click();
      });
      await new Promise((r) => setTimeout(r, 1200));
      const pdfPath = resolve('.cache', 'ui-upload.pdf');
      mkdirSync(dirname(pdfPath), { recursive: true });
      writeFileSync(pdfPath, '%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[]/Count 0>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n');
      const input = await page.$('#doc-file');
      if (input) {
        await input.uploadFile(pdfPath);
        await new Promise((r) => setTimeout(r, 400));
        await page.evaluate(() => {
          const btn = Array.from(document.querySelectorAll('button'))
            .find((b) => (b.innerText || '').trim() === 'Загрузить');
          if (btn) btn.click();
        });
        await new Promise((r) => setTimeout(r, 3000));
        documentUploaded = await page.evaluate(() => document.body.innerText.includes('ui-upload.pdf'));
        // Пока мы в карточке проекта — проверяем редактирование (CTL-06).
        await page.evaluate(() => {
          const tab = Array.from(document.querySelectorAll('button, a, [role=\"tab\"]'))
            .find((el) => (el.innerText || '').trim() === 'Обзор');
          if (tab) tab.click();
        });
        await new Promise((r) => setTimeout(r, 1200));
        const overviewTitle = await page.$("#overview-title");
        if (overviewTitle) {
          const renamed = uniqueTitle + ' (изм.)';
          await page.click('#overview-title', { clickCount: 3 });
          await page.type('#overview-title', renamed, { delay: 8 });
          await page.evaluate(() => {
            const btn = Array.from(document.querySelectorAll('button'))
              .find((b) => (b.innerText || '').trim() === 'Сохранить проект');
            if (btn) btn.click();
          });
          await new Promise((r) => setTimeout(r, 2500));
          projectRenamed = await page.evaluate((title) => document.body.innerText.includes(title), renamed);
          report.edit = { renamed, ok: projectRenamed };
        } else {
          report.edit = { renamed: null, ok: false, reason: 'no #overview-title' };
        }
      }
    }
  }
  check('документ загружается через UI', documentUploaded, uniqueTitle);
  check('проект редактируется через UI', projectRenamed, JSON.stringify(report.edit || {}));
  await shot('07-document-upload');

  // --- KPI аналитики рынка (MKT-09) --------------------------------------
  await page.evaluate(() => { window.location.hash = '#/analytics'; });
  await new Promise((r) => setTimeout(r, 1800));
  // Аналитика на 13.7M строк считается несколько секунд — ждём KPI до 25 с.
  let analyticsText = '';
  for (let i = 0; i < 25; i += 1) {
    analyticsText = await page.evaluate(() => document.body.innerText.slice(0, 6000));
    if (analyticsText.includes('Наблюдений')) break;
    await new Promise((r) => setTimeout(r, 1000));
  }
  const analyticsKpis = ['Наблюдений', 'Средняя цена', 'Медиана цены', 'Медиана ₽/м²'];
  const missedKpis = analyticsKpis.filter((label) => !analyticsText.includes(label));
  check('аналитика показывает KPI (медианы и квартили)', missedKpis.length === 0,
    missedKpis.join(', ') || 'KPI на месте');
  const chartsText = await page.evaluate(() => document.body.innerText.slice(0, 8000));
  const chartTitles = ['Срез по качеству предложения', 'Динамика медианы ₽/м² по месяцам', 'Медиана ₽/м² по типу объекта', 'Медиана ₽/м² по районам (топ-10)'];
  const missingCharts = chartTitles.filter((title) => !chartsText.includes(title));
  check('аналитика показывает графики (месяцы, типы, районы)', missingCharts.length === 0,
    missingCharts.join(', ') || '3 графика');
  await shot('09-analytics-kpi');

  // --- канбан-доска (CTL-01) --------------------------------------------
  await page.evaluate(() => { window.location.hash = '#/board'; });
  await new Promise((r) => setTimeout(r, 1800));
  const boardText = await page.evaluate(() => document.body.innerText);
  const boardColumns = ['Черновик', 'Проверка', 'Расчёт', 'Отчёт', 'Финализация', 'Завершён'];
  const missingColumns = boardColumns.filter((label) => !boardText.includes(label));
  check('доска показывает 6 этапов', missingColumns.length === 0, missingColumns.join(', ') || '6 колонок');
  const boardCards = await page.evaluate(() => document.querySelectorAll('button.ock-card').length);
  check('на доске есть карточки проектов', boardCards > 0, `карточек=${boardCards}`);
  await shot('10-board');

  // --- дашборд (CTL-13) ---------------------------------------------------
  await page.evaluate(() => { window.location.hash = '#/dashboard'; });
  await new Promise((r) => setTimeout(r, 1500));
  const dashText = await page.evaluate(() => document.body.innerText.slice(0, 4000));
  const kpiLabels = ['Всего проектов', 'В работе', 'На проверке', 'Завершено', 'Архив'];
  const missingKpi = kpiLabels.filter((label) => !dashText.includes(label));
  check('дашборд показывает 5 KPI', missingKpi.length === 0, missingKpi.join(', ') || '5 KPI');
  check('на дашборде есть последние проекты', /Последние проекты/.test(dashText) &&
    (await page.evaluate(() => document.querySelectorAll('table tbody tr').length)) > 0,
    `строк=${await page.evaluate(() => document.querySelectorAll('table tbody tr').length)}`);
  await shot('08-dashboard');

  // --- проект -------------------------------------------------------------
  await page.evaluate(() => { window.location.hash = '#/projects'; });
  await new Promise((r) => setTimeout(r, 1500));
  const rowCount = await page.evaluate(() => document.querySelectorAll('table tbody tr').length);
  check('в списке есть проекты', rowCount > 0, `строк=${rowCount}`);
  if (rowCount > 0) {
    // Ищем проект с утверждённым расчётом (E2E-проекты), чтобы проверить
    // сводку стоимости; иначе открываем первый.
    const projectSearch = await page.$('input[placeholder="Название или код проекта"]');
    if (projectSearch) {
      await page.click('input[placeholder="Название или код проекта"]', { clickCount: 3 });
      await page.type('input[placeholder="Название или код проекта"]', 'E2E', { delay: 8 });
      await new Promise((r) => setTimeout(r, 1200));
    }
    await page.evaluate(() => {
      const row = document.querySelector('table tbody tr');
      const clickable = row.querySelector('a, button, [role="link"]') || row;
      clickable.click();
    });
    await new Promise((r) => setTimeout(r, 2000));
    const text = await page.evaluate(() => document.body.innerText.slice(0, 6000));
    check('карточка проекта открылась', text.toLowerCase().includes('проект') || text.includes('Объект'), text.slice(0, 120).replace(/\s+/g, ' '));
    check('виден блок готовности к отчёту', /Готовность к отчёту/.test(text) && /Заполнено \d+ из \d+/.test(text),
      (text.match(/Заполнено \d+ из \d+/) || [''])[0]);
    check('виден процент готовности объекта', /Готовность объекта: \d+ %/.test(text),
      (text.match(/Готовность объекта: \d+ %/) || [''])[0]);
    const valuationShown = /Стоимость объекта/.test(text) && /₽/.test(text);
    check('видна сводка стоимости с суммой', valuationShown,
      (text.match(/Стоимость объекта[\s\S]{0,80}/) || [''])[0].replace(/\s+/g, ' '));
    await shot('03-project');
    // Вкладки проекта: каждая должна отрисоваться без ошибок.
    const tabs = [
      ['Документы', ['документ']],
      ['Факты', ['факт']],
      ['Аналоги', ['аналог']],
      ['Расчёт', ['расчёт', 'подход']],
      ['Черновик отчёта', ['черновик', 'раздел']],
      ['Проверка', ['провер']],
      ['Отчёты', ['отчёт']],
      ['Задания', ['задан']]
    ];
    const tabResults = [];
    for (const [label, needles] of tabs) {
      const clicked = await page.evaluate((text) => {
        const candidates = Array.from(document.querySelectorAll('button, a, [role="tab"]'));
        const tab = candidates.find((el) => (el.innerText || '').trim() === text);
        if (tab) { tab.click(); return true; }
        return false;
      }, label);
      await new Promise((r) => setTimeout(r, 900));
      const body = await page.evaluate(() => document.body.innerText.slice(0, 5000).toLowerCase());
      tabResults.push({ label, clicked, ok: clicked && needles.some((n) => body.includes(n)) });
    }
    const failedTabs = tabResults.filter((t) => !t.ok).map((t) => t.label);
    check('вкладки проекта открываются', failedTabs.length === 0, failedTabs.join(', ') || `${tabResults.length} вкладок`);

    // Предпросмотр отчёта (REP-01): данные из снапшота финализации.
    await page.evaluate(() => {
      const tab = Array.from(document.querySelectorAll('button, a, [role="tab"]'))
        .find((el) => (el.innerText || '').trim() === 'Отчёты');
      if (tab) tab.click();
    });
    await new Promise((r) => setTimeout(r, 1500));
    const reportsText = await page.evaluate(() => document.body.innerText.slice(0, 5000));
    check('виден предпросмотр отчёта', /Предпросмотр отчёта/.test(reportsText) && /Итог/i.test(reportsText),
      (reportsText.match(/Предпросмотр отчёта[\s\S]{0,120}/) || [''])[0].replace(/\s+/g, ' '));
    report.project_tabs = tabResults;


  }

  const serverErrors = report.http_errors.filter((e) => e.status >= 500);
  check('нет ошибок в консоли браузера', report.console_errors.length === 0, report.console_errors.slice(0, 3).join(' | '));
  check('нет 5xx ответов', serverErrors.length === 0, serverErrors.slice(0, 3).map((e) => e.status + ' ' + e.url).join(' | '));
  check('нет упавших запросов', report.failed_requests.length === 0, report.failed_requests.slice(0, 3).join(' | '));
} catch (error) {
  check('сценарий выполнен без исключения', false, String(error).slice(0, 400));
  await shot('error');
} finally {
  report.finished_at = new Date().toISOString();
  writeFileSync(join(outDir, 'browser-report.json'), JSON.stringify(report, null, 2), 'utf8');
  await browser.close();
}

const failed = report.checks.filter((c) => !c.ok);
console.log(`\nИтого: ${report.checks.length} проверок, ${failed.length} провалено`);
process.exit(failed.length === 0 ? 0 : 1);
