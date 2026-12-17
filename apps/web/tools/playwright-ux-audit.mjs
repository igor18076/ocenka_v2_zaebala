// Playwright UX / accessibility audit для Ocenka Web.
//
// Запуск (нужны playwright-core и установленный Chrome):
//   $env:OCENKA_PW = '<dev-пароль>'; node apps/web/tools/playwright-ux-audit.mjs --base http://192.168.0.28:8080
// Результат: .cache/ux/playwright-report.json + скриншоты .cache/ux/shots/*.png.
// Проверяет: доступные имена, labels, focus-visible, skip-link, focus trap,
// URL-состояние фильтров, мобильную вёрстку (overflow, font-size, hit targets),
// prefers-reduced-motion, отображение rooms/floor в кандидатах, админ-импорт ADS,
// консольные/сетевые ошибки. Не создаёт и не изменяет данные (только чтение/UI).
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..', '..');
function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
}
const base = arg('base', process.env.OCENKA_BASE || 'http://localhost:8080').replace(/\/+$/, '');
const email = arg('email', 'appraiser@ocenka.local');
const adminEmail = arg('admin-email', 'orgadmin@ocenka.local');
const password = arg('password', process.env.OCENKA_PW || '');
const outDir = resolve(repoRoot, arg('out', '.cache/ux'));
const shotsDir = join(outDir, 'shots');
const chromePath = arg('chrome', process.env.CHROME_PATH || 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe');
const TENANT = '11111111-1111-4111-8111-111111111111';
const PROJECT_ROOMS = '4d223b95-775c-4e47-af29-5b2c459f7665'; // E2E CHECK-ROOMS (архивный тестовый проект с rooms/floor)
if (!password) { console.error('нужен --password или OCENKA_PW'); process.exit(2); }
mkdirSync(shotsDir, { recursive: true });

const report = { started_at: new Date().toISOString(), base, checks: [], issues: [], screens: {}, console_errors: [], http_errors: [] };
function check(name, ok, detail) {
  report.checks.push({ name, ok: !!ok, detail: detail == null ? '' : String(detail).slice(0, 700) });
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + String(detail).slice(0, 220) : ''}`);
}
function issue(name, detail) { report.issues.push({ name, detail: String(detail || '').slice(0, 500) }); }

const browser = await chromium.launch({ executablePath: chromePath, headless: true, args: ['--no-sandbox', '--disable-dev-shm-usage'] });

async function newContext(opts = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'ru-RU', ...opts });
  ctx.on('page', (page) => attach(page));
  return ctx;
}
function attach(page) {
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text().slice(0, 400);
    if (/Failed to load resource/i.test(text)) return;
    report.console_errors.push(text);
  });
  page.on('pageerror', (e) => report.console_errors.push('pageerror: ' + String(e).slice(0, 400)));
  page.on('response', (res) => {
    if (res.status() >= 400) report.http_errors.push({ status: res.status(), url: res.url().replace(base, '') });
  });
}

async function login(ctx, who = email) {
  const page = await ctx.newPage();
  await page.goto(`${base}/api/v1/auth/login?tenant=${encodeURIComponent(TENANT)}`, { waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => {});
  if (page.url().includes('/dex/')) {
    await page.fill('input[name="login"], #login', who);
    await page.fill('input[name="password"], #password', password);
    await Promise.all([
      page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => null),
      page.click('button[type="submit"], #submit'),
    ]);
  }
  await page.waitForSelector('.app-shell, #app', { timeout: 30000 }).catch(() => {});
  await page.waitForTimeout(800);
  // Онбординг-тур при первом входе — пропускаем (проверяется отдельным browser-check).
  for (let i = 0; i < 3; i += 1) {
    const skip = page.getByRole('button', { name: /Пропустить/i }).first();
    if (await skip.count() && await skip.isVisible().catch(() => false)) {
      await skip.click().catch(() => {});
      await page.waitForTimeout(350);
    } else break;
  }
  return page;
}

async function go(page, hash, wait = 1400) {
  await page.goto(`${base}/#/${hash}`, { waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => {});
  await page.waitForTimeout(wait);
}
async function shot(page, name) {
  const file = join(shotsDir, `${name}.png`);
  await page.screenshot({ path: file, fullPage: false }).catch(() => {});
  return file;
}

async function auditDom(page, name, { mobile = false } = {}) {
  const data = await page.evaluate(({ mobile }) => {
    const vis = (el) => {
      const r = el.getBoundingClientRect();
      const s = getComputedStyle(el);
      return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && r.bottom > 0 && r.top < innerHeight + 200;
    };
    const txt = (el) => (el.innerText || el.textContent || '').trim().replace(/\s+/g, ' ');
    const accessibleName = (el) => {
      const aria = el.getAttribute('aria-label');
      if (aria && aria.trim()) return aria.trim();
      const lb = el.getAttribute('aria-labelledby');
      if (lb) {
        const t = lb.split(/\s+/).map((id) => (document.getElementById(id) || {}).innerText || '').join(' ').trim();
        if (t) return t;
      }
      const tag = el.tagName;
      if (tag === 'INPUT' || tag === 'SELECT' || tag === 'TEXTAREA') {
        if (el.labels && el.labels.length) return [...el.labels].map(txt).join(' ').trim();
        return (el.getAttribute('title') || '').trim();
      }
      return txt(el) || (el.getAttribute('title') || '').trim();
    };
    const controls = [...document.querySelectorAll('button, a[href], input:not([type="hidden"]), select, textarea, [role="button"], [tabindex]:not([tabindex="-1"])')].filter(vis);
    const unnamed = controls.filter((el) => !accessibleName(el)).map((el) => ({
      tag: el.tagName || '', name: txt(el).slice(0, 40), cls: el.className || '',
      aria: el.getAttribute('aria-label'), href: el.getAttribute('href'),
      html: (el.outerHTML || '').slice(0, 140),
    }));
    const unlabeledInputs = [...document.querySelectorAll('input:not([type="hidden"]), select, textarea')].filter(vis).filter((el) => {
      if (el.getAttribute('aria-label') || el.getAttribute('aria-labelledby')) return false;
      return !(el.labels && el.labels.length);
    }).map((el) => ({ tag: el.tagName, id: el.id, name: el.name, type: el.type || '', placeholder: el.getAttribute('placeholder') }));
    const smallTargets = controls.filter((el) => {
      if (['A', 'INPUT', 'SELECT', 'TEXTAREA'].includes(el.tagName) && !mobile) return false;
      const r = el.getBoundingClientRect();
      return (r.width < 24 || r.height < 24);
    }).map((el) => ({ tag: el.tagName, name: txt(el).slice(0, 40) || el.getAttribute('aria-label') || '', w: Math.round(el.getBoundingClientRect().width), h: Math.round(el.getBoundingClientRect().height) }));
    const mobileSmallTargets = mobile ? controls.filter((el) => {
      if (el.tagName === 'A') return false; // inline links допускаются
      const r = el.getBoundingClientRect();
      return (r.width < 44 || r.height < 44) && el.offsetParent !== null;
    }).map((el) => ({ tag: el.tagName, name: txt(el).slice(0, 40) || el.getAttribute('aria-label') || '', w: Math.round(el.getBoundingClientRect().width), h: Math.round(el.getBoundingClientRect().height) })) : [];
    const tinyInputs = mobile ? [...document.querySelectorAll('input:not([type="hidden"]), select, textarea')].filter(vis).map((el) => ({ id: el.id, fs: parseFloat(getComputedStyle(el).fontSize), type: el.type || el.tagName })).filter((x) => x.fs < 16) : [];
    const headings = [...document.querySelectorAll('h1,h2,h3,h4')].filter(vis).map((el) => ({ level: Number(el.tagName[1]), text: txt(el).slice(0, 90) }));
    const h1 = headings.filter((x) => x.level === 1);
    const skip = [...document.querySelectorAll('a')].find((a) => /Перейти к содержимому/i.test(a.textContent || ''));
    const images = [...document.querySelectorAll('img')].filter(vis).filter((i) => !i.getAttribute('alt') && i.getAttribute('aria-hidden') !== 'true').map((i) => i.getAttribute('src'));
    const live = [...document.querySelectorAll('[aria-live]')].map((e) => e.getAttribute('aria-live'));
    const styles = {
      overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      mainScroll: (() => { const m = document.querySelector('.app-content'); return m ? m.scrollWidth - m.clientWidth : null; })(),
      scrollBehavior: getComputedStyle(document.querySelector('.app-content') || document.body).scrollBehavior,
      themeColor: (document.querySelector('meta[name="theme-color"]') || {}).content || null,
      tabularTables: [...document.querySelectorAll('.ock-table td, .ock-table th')].slice(0, 3).every((e) => /tabular-nums/.test(getComputedStyle(e).fontVariantNumeric || '')),
      touchActionButtons: [...document.querySelectorAll('button')].slice(0, 3).map((e) => getComputedStyle(e).touchAction),
    };
    return { title: document.title, hash: location.hash, controls: controls.length, unnamed, unlabeledInputs, smallTargets, mobileSmallTargets, tinyInputs, h1: h1.length, headings: headings.slice(0, 10), skipLink: !!skip, imagesWithoutAlt: images, liveRegions: live.length, styles };
  }, { mobile });
  report.screens[name] = data;
  const criticalUnnamed = data.unnamed.filter((x) => x.tag !== 'INPUT' && x.tag !== 'SELECT' && x.tag !== 'TEXTAREA');
  check(`${name}: есть заголовок h1`, data.h1 === 1, `h1=${data.h1}; title=${data.title}`);
  check(`${name}: доступные имена у кнопок/ссылок`, criticalUnnamed.length === 0, criticalUnnamed.map((x) => `${x.tag}:${x.name}`).slice(0, 5).join(' | '));
  check(`${name}: inputs/select имеют label или aria-label`, data.unlabeledInputs.length === 0, JSON.stringify(data.unlabeledInputs.slice(0, 4)));
  check(`${name}: нет мелких hit-target (<24px)`, data.smallTargets.length === 0, data.smallTargets.slice(0, 5).map((x) => `${x.tag} ${x.w}x${x.h} ${x.name}`).join(' | '));
  check(`${name}: нет горизонтального overflow`, (data.styles.overflowX || 0) <= 1 && (data.styles.mainScroll == null || data.styles.mainScroll <= 1), `doc=${data.styles.overflowX}, main=${data.styles.mainScroll}`);
  if (mobile) {
    check(`${name}: мобильные input font-size >= 16px`, data.tinyInputs.length === 0, JSON.stringify(data.tinyInputs.slice(0, 5)));
    check(`${name}: мобильные hit-targets >= 44px`, data.mobileSmallTargets.length === 0, data.mobileSmallTargets.slice(0, 6).map((x) => `${x.tag} ${x.w}x${x.h} ${x.name}`).join(' | '));
  }
  return data;
}

try {
  // ---------------- Desktop appraiser: screens ----------------
  const ctx = await newContext();
  const page = await login(ctx);

  // Skip link + keyboard: ссылка первая в DOM/tab-порядке; при фокусе видима; Enter переводит фокус
  // в main-content БЕЗ смены hash-маршрута (иначе hash-роутер уходит на NotFound).
  await go(page, 'projects');
  const skipOrder = await page.evaluate(() => {
    const all = [...document.querySelectorAll('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])')].filter((el) => !el.disabled && el.offsetParent !== null && el.tabIndex >= 0);
    return { first: all[0] && all[0].className, skipTabIndex: (document.querySelector('.skip-link') || {}).tabIndex };
  });
  await page.evaluate(() => { const a = document.querySelector('.skip-link'); if (a) a.focus(); });
  await page.waitForTimeout(150);
  const skipInfo = await page.evaluate(() => { const a = document.activeElement; const r = a.getBoundingClientRect(); const s = getComputedStyle(a); return { text: (a.innerText || '').trim(), cls: a.className, top: r.top, h: r.height, outline: s.outlineStyle, shadow: s.boxShadow }; });
  check('skip-link первый в tab-порядке, при фокусе видим', /skip-link/.test(String(skipOrder.first)) && skipOrder.skipTabIndex === 0 && /Перейти к содержимому/i.test(skipInfo.text) && skipInfo.top >= 0 && skipInfo.top < 80, JSON.stringify({ skipOrder, cls: skipInfo.cls, top: Math.round(skipInfo.top) }));
  const hashBeforeSkip = await page.evaluate(() => location.hash);
  await page.keyboard.press('Enter');
  await page.waitForTimeout(400);
  const afterSkip = await page.evaluate(() => ({ hash: location.hash, active: document.activeElement && (document.activeElement.id || document.activeElement.tagName), text: (document.body.innerText || '').slice(0, 120).replace(/\s+/g, ' ') }));
  check('skip-link переводит фокус в main-content (hash-маршрут не ломается)', afterSkip.active === 'main-content' && afterSkip.hash === hashBeforeSkip, JSON.stringify(afterSkip));
  // Focus-visible: пройти Tab-ом 8 фокусируемых элементов и проверить наличие кольца/тени.
  await go(page, 'projects');
  await page.evaluate(() => { if (document.activeElement && document.activeElement.blur) document.activeElement.blur(); });
  const ringResults = [];
  for (let i = 0; i < 8; i += 1) {
    await page.keyboard.press('Tab');
    const r = await page.evaluate(() => {
      const el = document.activeElement;
      if (!el) return null;
      const s = getComputedStyle(el);
      return { tag: el.tagName, name: ((el.innerText || '').trim() || el.getAttribute('aria-label') || '').slice(0, 30), outline: s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) > 0, shadow: s.boxShadow && s.boxShadow !== 'none' };
    });
    if (r) ringResults.push(r);
  }
  const noRing = ringResults.filter((r) => !r.outline && !r.shadow);
  check('focus-visible кольцо у первых 8 фокусируемых элементов', noRing.length === 0 && ringResults.length >= 6, noRing.map((x) => `${x.tag}:${x.name}`).join(' | ') || `проверено=${ringResults.length}`);

  // Modal focus trap + Escape + возврат фокуса.
  const newBtn = page.getByRole('button', { name: /Новый проект/i }).first();
  await newBtn.click();
  await page.waitForSelector('[role="dialog"]', { timeout: 5000 });
  await page.waitForTimeout(250);
  const modalStart = await page.evaluate(() => ({ inDialog: !!(document.activeElement && document.activeElement.closest('[role="dialog"]')), active: document.activeElement && document.activeElement.tagName }));
  let stayed = true;
  for (let i = 0; i < 9; i += 1) {
    await page.keyboard.press('Tab');
    const inside = await page.evaluate(() => !!(document.activeElement && document.activeElement.closest('[role="dialog"]')));
    if (!inside) stayed = false;
  }
  await page.keyboard.press('Escape');
  await page.waitForTimeout(300);
  const modalEnd = await page.evaluate(() => ({ open: !!document.querySelector('[role="dialog"]'), activeText: ((document.activeElement && document.activeElement.innerText) || '').trim().slice(0, 30) }));
  check('модалка: фокус внутри, Tab не выходит, Escape закрывает и возвращает фокус', modalStart.inDialog && stayed && !modalEnd.open && /Новый проект/i.test(modalEnd.activeText), JSON.stringify({ modalStart, stayed, modalEnd }));

  // Проекты: фильтры в URL, reload, Back/Forward.
  await go(page, 'projects?q=Демо&status=FINALIZED');
  await page.waitForTimeout(900);
  const urlState1 = await page.evaluate(() => ({ hash: location.hash, q: (document.getElementById('projects-search') || {}).value || '', s: (document.getElementById('projects-status') || {}).value || '', rows: document.querySelectorAll('table tbody tr').length }));
  check('URL-фильтры проектов применяются из ссылки', urlState1.q === 'Демо' && urlState1.s === 'FINALIZED', JSON.stringify(urlState1));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(1300);
  const urlState2 = await page.evaluate(() => ({ q: (document.getElementById('projects-search') || {}).value || '', s: (document.getElementById('projects-status') || {}).value || '' }));
  check('URL-фильтры проектов выживают reload', urlState2.q === 'Демо' && urlState2.s === 'FINALIZED', JSON.stringify(urlState2));
  await page.evaluate(() => { location.hash = '#/projects'; });
  await page.waitForTimeout(900);
  await page.evaluate(() => { location.hash = '#/projects?status=ARCHIVED'; });
  await page.waitForTimeout(900);
  await page.evaluate(() => history.back());
  await page.waitForTimeout(900);
  const urlState3 = await page.evaluate(() => ({ hash: location.hash, s: (document.getElementById('projects-status') || {}).value || '' }));
  check('Back восстанавливает предыдущее состояние фильтра', urlState3.s === '', JSON.stringify(urlState3));

  // Screens + DOM audit.
  const screens = [
    ['projects', 'projects'],
    ['dashboard', 'dashboard'],
    ['analytics', 'analytics'],
    ['board', 'board'],
    ['audit', 'audit'],
  ];
  for (const [name, hash] of screens) {
    await go(page, hash, 1600);
    await auditDom(page, `desktop-${name}`);
    await shot(page, `desktop-${name}`);
  }

  // Компараблы: rooms/floor из candidate snapshot отображаются в UI.
  await go(page, `projects/${PROJECT_ROOMS}/comparables`, 2200);
  const compText = await page.evaluate(() => document.body.innerText);
  check('UI кандидатов показывает комнатность из snapshot', /Комнатность:\s*2 комн\./.test(compText), (compText.match(/Комнатность:[^\n]{0,30}/) || [''])[0]);
  check('UI кандидатов показывает этаж/этажность из snapshot', /Этаж:\s*\d+\s*\/\s*\d+\s*эт\./.test(compText), (compText.match(/Этаж:[^\n]{0,30}/) || [''])[0]);
  await shot(page, 'desktop-comparables-rooms');
  await auditDom(page, 'desktop-comparables');

  // Reduced motion: контекст с prefers-reduced-motion=reduce.
  const ctxRm = await newContext({ reducedMotion: 'reduce' });
  const pRm = await login(ctxRm);
  await go(pRm, 'projects', 1000);
  const rm = await pRm.evaluate(() => ({ scroll: getComputedStyle(document.querySelector('.app-content') || document.body).scrollBehavior, anim: getComputedStyle(document.querySelector('.spinner') || document.body).animationDuration, canvas: document.querySelectorAll('canvas').length }));
  check('prefers-reduced-motion отключает smooth-scroll/анимации', rm.scroll === 'auto' && (rm.anim === '0.01ms' || rm.anim === '0s' || rm.anim === '1e-05s'), JSON.stringify(rm));
  await ctxRm.close();

  // Мобильная вёрстка 390×844.
  const ctxM = await newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2 });
  const pM = await login(ctxM);
  await go(pM, 'projects', 1400);
  const mProjects = await auditDom(pM, 'mobile-projects', { mobile: true });
  await shot(pM, 'mobile-projects');
  await go(pM, `projects/${PROJECT_ROOMS}/comparables`, 2000);
  const mComp = await auditDom(pM, 'mobile-comparables', { mobile: true });
  await shot(pM, 'mobile-comparables');
  // ключевые мобильные элементы: кнопки/инпуты >= 44, font-size >= 16
  check('mobile: кнопки/инпуты >= 44px (без inline-ссылок)', mProjects.mobileSmallTargets.length === 0 && mComp.mobileSmallTargets.length === 0, `projects=${mProjects.mobileSmallTargets.length}, comps=${mComp.mobileSmallTargets.length}`);
  await ctxM.close();

  // Admin: импорт ADS (orgadmin).
  const ctxA = await newContext();
  let pA;
  try {
    pA = await login(ctxA, adminEmail);
    await go(pA, 'admin', 1700);
    const adminText = await pA.evaluate(() => document.body.innerText);
    const importTab = pA.getByRole('button', { name: /Импорт объявлений/i }).first();
    if (await importTab.count()) { await importTab.click(); await pA.waitForTimeout(1500); }
    const impText = await pA.evaluate(() => document.body.innerText);
    check('админ-панель: вкладка импорта ADS открывается', /Импорт объявлений|ADS|выгрузк/i.test(impText), impText.slice(0, 120).replace(/\s+/g, ' '));
    await shot(pA, 'desktop-admin-import');
    await auditDom(pA, 'desktop-admin-import');
  } catch (err) {
    issue('admin-login', String(err.message || err));
    check('админ-панель: вход и вкладка импорта ADS', false, String(err.message || err));
  }
  await ctxA.close();

  // Итог по консоли/5xx.
  check('нет ошибок в консоли браузера', report.console_errors.length === 0, report.console_errors.slice(0, 4).join(' | '));
  const serverErrors = report.http_errors.filter((e) => e.status >= 500);
  check('нет 5xx ответов', serverErrors.length === 0, serverErrors.slice(0, 4).map((e) => e.status + ' ' + e.url).join(' | '));
  await ctx.close();
} catch (error) {
  check('аудит выполнен без исключения', false, String(error && (error.stack || error.message || error)).slice(0, 500));
} finally {
  await browser.close();
  report.finished_at = new Date().toISOString();
  report.summary = { total: report.checks.length, passed: report.checks.filter((c) => c.ok).length, failed: report.checks.filter((c) => !c.ok).length, issues: report.issues.length };
  writeFileSync(join(outDir, 'playwright-report.json'), JSON.stringify(report, null, 2));
  console.log(`\nSUMMARY total=${report.summary.total} passed=${report.summary.passed} failed=${report.summary.failed}`);
  process.exit(report.summary.failed === 0 ? 0 : 1);
}
