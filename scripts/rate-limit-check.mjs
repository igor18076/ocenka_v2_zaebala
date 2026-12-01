#!/usr/bin/env node
/*
 * Проверка rate limiting Caddy в production-профиле (LA25).
 *
 * Локальный curl даёт ~11 запросов/с, поэтому порог зоны (200 событий/с) не
 * достигается. Node с keep-alive и параллельными запросами даёт тысячи запросов
 * в секунду без установки внешних инструментов.
 *
 * Запуск: node scripts/rate-limit-check.mjs --url https://localhost:8443/healthz
 *        [--requests 3000] [--concurrency 64] [--insecure]
 */
import { writeFileSync } from 'node:fs';

const args = process.argv.slice(2);
const arg = (name, fallback) => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback;
};

const url = arg('url', 'https://localhost:8443/healthz');
const total = Number(arg('requests', '3000'));
const concurrency = Number(arg('concurrency', '64'));
const insecure = args.includes('--insecure') || url.startsWith('https://localhost');

if (insecure) {
  process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';
}

const results = { 200: 0, 429: 0, other: 0, errors: 0 };
const otherCodes = new Map();
let issued = 0;

async function worker() {
  while (issued < total) {
    issued += 1;
    try {
      const resp = await fetch(url, { redirect: 'manual' });
      if (resp.status === 200) results[200] += 1;
      else if (resp.status === 429) results[429] += 1;
      else {
        results.other += 1;
        otherCodes.set(resp.status, (otherCodes.get(resp.status) || 0) + 1);
      }
      // Тело не нужно: освобождаем соединение для переиспользования.
      await resp.arrayBuffer();
    } catch (err) {
      results.errors += 1;
    }
  }
}

const started = Date.now();
await Promise.all(Array.from({ length: concurrency }, () => worker()));
const elapsedMs = Date.now() - started;

const report = {
  generated_at: new Date().toISOString(),
  url,
  requests: total,
  concurrency,
  elapsed_ms: elapsedMs,
  rate_per_second: Math.round((total / elapsedMs) * 1000),
  statuses: results,
  other_statuses: Object.fromEntries(otherCodes),
  rate_limited: results[429] > 0,
};
writeFileSync('.cache/rate-limit-check.json', JSON.stringify(report, null, 2));
console.log(JSON.stringify(report, null, 2));
process.exit(report.rate_limited ? 0 : 1);
