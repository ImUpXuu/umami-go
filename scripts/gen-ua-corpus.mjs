#!/usr/bin/env node
/**
 * Generates internal/ingest/testdata/ua_corpus.json — the ground truth for the
 * user-agent-dependent parts of umami's ingestion path.
 *
 * It reproduces, exactly, the three third-party computations that
 * src/lib/detect.ts + src/app/api/{send,record}/route.ts depend on:
 *
 *   browser = browserName(userAgent)        (detect-browser)
 *   os      = detectOS(userAgent)           (detect-browser)
 *   isbot   = isbot(userAgent)              (isbot, used as the ingestion bot gate)
 *   device  = getDevice(userAgent, screen)  (ua-parser-js + umami's laptop rule)
 *             UAParser(ua).device.type || 'desktop'
 *             if type === 'desktop' && screen && screen.split('x')[0] <= 1920 -> 'laptop'
 *
 * The three packages are loaded by absolute path from the reference
 * installation so this script never needs its own node_modules and never
 * touches the reference repo.
 *
 * Regenerate with:
 *   cd /home/hatch/workspace/projects/umami-go && node scripts/gen-ua-corpus.mjs
 *
 * Output is deterministic: fixed input order, no timestamps, no randomness.
 */

import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);

const NODE_MODULES = '/home/hatch/workspace/builds/umami-ref/node_modules';
const detectBrowser = require(path.join(NODE_MODULES, 'detect-browser'));
const { UAParser } = require(path.join(NODE_MODULES, 'ua-parser-js'));
const { isBot } = require(path.join(NODE_MODULES, 'isbot'));

const { browserName, detectOS } = detectBrowser;

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(SCRIPT_DIR, '..');
const OUT_FILE = path.join(REPO_ROOT, 'internal', 'ingest', 'testdata', 'ua_corpus.json');

/** Screens used to exercise the laptop rule (all widths <= 1920). */
const SCREENS = ['', '1920x1080', '390x844'];

/** Exact port of getDevice() from src/lib/detect.ts. */
function getDevice(userAgent, screen = '') {
  const { device } = UAParser(userAgent);
  const [width] = screen.split('x');
  const type = device?.type || 'desktop';
  if (type === 'desktop' && screen && +width <= 1920) {
    return 'laptop';
  }
  return type;
}

/**
 * UA list. `label` is only for human inspection; it is not part of umami's
 * behaviour. Categories:
 *   persona:*   upstream umami test dataset (tests/api/seed/dataset.ts PERSONAS)
 *   real:*      realistic current browsers
 *   bot:*       crawlers, HTTP clients, headless browsers, empty UA
 *   tricky:*    near-misses aimed at isbot's lookaround patterns
 */
const UAS = [
  // -------------------------------------------------------------------------
  // Upstream umami test-dataset personas (verbatim from dataset.ts PERSONAS)
  // -------------------------------------------------------------------------
  {
    label: 'persona:alice/chrome-win10',
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36',
  },
  {
    label: 'persona:bob/safari-macos14',
    userAgent:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_4) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15',
  },
  {
    label: 'persona:carol/firefox-linux',
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64; rv:125.0) Gecko/20100101 Firefox/125.0',
  },
  {
    label: 'persona:dave/chrome-android14-pixel8',
    userAgent:
      'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Mobile Safari/537.36',
  },
  {
    label: 'persona:erin/safari-iphone-ios17',
    userAgent:
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1',
  },
  {
    label: 'persona:frank/edge-win10',
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 Edg/124.0.0.0',
  },

  // -------------------------------------------------------------------------
  // Realistic current browsers
  // -------------------------------------------------------------------------
  {
    label: 'real:chrome125-win10',
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36',
  },
  {
    label: 'real:edge125-win10',
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36 Edg/125.0.0.0',
  },
  {
    label: 'real:firefox126-win10',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:126.0) Gecko/20100101 Firefox/126.0',
  },
  {
    label: 'real:chrome125-macos14',
    userAgent:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36',
  },
  {
    label: 'real:safari17.5-macos14',
    userAgent:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15',
  },
  {
    label: 'real:firefox126-macos14',
    userAgent:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 14.5; rv:126.0) Gecko/20100101 Firefox/126.0',
  },
  {
    label: 'real:edge125-macos14',
    userAgent:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15 Edg/125.0.0.0',
  },
  {
    label: 'real:chrome125-linux',
    userAgent:
      'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36',
  },
  {
    label: 'real:firefox126-ubuntu',
    userAgent: 'Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:126.0) Gecko/20100101 Firefox/126.0',
  },
  {
    label: 'real:opera111-win10',
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36 OPR/111.0.0.0',
  },
  {
    label: 'real:safari17.5-iphone-ios17',
    userAgent:
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1',
  },
  {
    label: 'real:crios125-iphone-ios17',
    userAgent:
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/125.0.6422.80 Mobile/15E148 Safari/604.1',
  },
  {
    label: 'real:fxios126-iphone-ios17',
    userAgent:
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/126.0 Mobile/15E148 Safari/605.1.15',
  },
  {
    label: 'real:safari17.5-ipad-ipados17',
    userAgent:
      'Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1',
  },
  {
    label: 'real:chrome125-android14-pixel8',
    userAgent:
      'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36',
  },
  {
    label: 'real:chrome125-android14-galaxy-s24',
    userAgent:
      'Mozilla/5.0 (Linux; Android 14; SM-S928B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36',
  },
  {
    label: 'real:chrome125-android14-galaxy-a54',
    userAgent:
      'Mozilla/5.0 (Linux; Android 14; SM-A546B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Mobile Safari/537.36',
  },
  {
    label: 'real:chrome125-android14-galaxy-tab-s9',
    userAgent:
      'Mozilla/5.0 (Linux; Android 14; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36',
  },
  {
    label: 'real:ie11-win10',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Trident/7.0; rv:11.0) like Gecko',
  },

  // -------------------------------------------------------------------------
  // Bots / crawlers / HTTP clients / headless / empty
  // -------------------------------------------------------------------------
  {
    label: 'bot:googlebot',
    userAgent: 'Googlebot/2.1 (+http://www.google.com/bot.html)',
  },
  {
    label: 'bot:googlebot-compatible',
    userAgent: 'Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)',
  },
  {
    label: 'bot:bingbot',
    userAgent: 'Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)',
  },
  {
    label: 'bot:bingbot-chrome-ua',
    userAgent:
      'Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm) Chrome/116.0.1938.76 Safari/537.36',
  },
  {
    label: 'bot:curl-8.4.0',
    userAgent: 'curl/8.4.0',
  },
  {
    label: 'bot:python-requests-2.31',
    userAgent: 'python-requests/2.31.0',
  },
  {
    label: 'bot:go-http-client-1.1',
    userAgent: 'Go-http-client/1.1',
  },
  {
    label: 'bot:headlesschrome',
    userAgent:
      'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/125.0.6422.60 Safari/537.36',
  },
  {
    label: 'bot:playwright',
    userAgent:
      'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/125.0.6422.60 Safari/537.36 Playwright/1.44.0',
  },
  {
    label: 'bot:node-fetch',
    userAgent: 'node-fetch/1.0 (+https://github.com/bitinn/node-fetch)',
  },
  {
    label: 'bot:facebookexternalhit',
    userAgent: 'facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)',
  },
  {
    label: 'bot:facebookexternalhit-compatible',
    userAgent:
      'Mozilla/5.0 (compatible; FacebookExternalHit/1.1; +http://www.facebook.com/externalhit_uatext.php)',
  },
  {
    label: 'bot:slackbot',
    userAgent: 'Slackbot 1.0 (+https://api.slack.com/robots)',
  },
  {
    label: 'bot:slackbot-linkexpanding',
    userAgent: 'Mozilla/5.0 (compatible; Slackbot-LinkExpanding 1.0; +https://api.slack.com/robots)',
  },
  {
    label: 'bot:empty',
    userAgent: '',
  },
  {
    label: 'bot:wget',
    userAgent: 'Wget/1.21.4',
  },
  {
    label: 'bot:yandexbot',
    userAgent: 'Mozilla/5.0 (compatible; YandexBot/3.0; +http://yandex.com/bots)',
  },
  {
    label: 'bot:ahrefsbot',
    userAgent: 'Mozilla/5.0 (compatible; AhrefsBot/7.0; +http://ahrefs.com/robot/)',
  },
  {
    label: 'bot:semrushbot',
    userAgent: 'Mozilla/5.0 (compatible; SemrushBot/7~bl; +http://www.semrush.com/bot.html)',
  },
  {
    label: 'bot:postman-runtime',
    userAgent: 'PostmanRuntime/7.37.3',
  },
  {
    label: 'bot:apache-httpclient',
    userAgent: 'Apache-HttpClient/4.5.14 (Java/17.0.9)',
  },
  {
    label: 'bot:linkedinbot',
    userAgent:
      'LinkedInBot/1.0 (compatible; Mozilla/5.0; Apache-HttpClient +http://www.linkedin.com)',
  },

  // -------------------------------------------------------------------------
  // Tricky near-misses targeting isbot's lookaround patterns
  // -------------------------------------------------------------------------
  {
    // ^mozilla/\d\.\d\s\(...\)$ — generic "compatible" wrapper, matches even
    // though "sapphire" is excluded by the news pattern. Kept as a control.
    label: 'tricky:newssapphire',
    userAgent: 'Mozilla/5.0 (compatible; newssapphire/1.0)',
  },
  {
    // (?<! channel/|google/)google(?!(?:wv|app|/google| pixel))
    label: 'tricky:googlebot-lookaround',
    userAgent: 'Mozilla/5.0 (compatible; Googlebot/2.1)',
  },
  {
    // "Channel/" is a negative lookbehind context: must NOT be flagged by the
    // google rule; not flagged by anything else either -> not a bot.
    label: 'tricky:chrome-channel-google-negative',
    userAgent: 'Mozilla/5.0 Chrome/120 Channel/1.0',
  },
  {
    // (?<!cam)scan
    label: 'tricky:mozilla-scan',
    userAgent: 'Mozilla/5.0 scan',
  },
  {
    // ^mozilla/\d\.\d\s[\w\.-]+$ wins first (libhttp has no slash) -> bot
    label: 'tricky:libhttp',
    userAgent: 'Mozilla/5.0 libhttp',
  },
  {
    // (?<! cu)bots?(?:\b|_)
    label: 'tricky:bots-underscore',
    userAgent: 'Mozilla/5.0 (X11; Linux) bots_',
  },
  {
    // (?<!cam)scan — "cu-scan" is not "camscan", so the lookbehind does not
    // block it -> bot
    label: 'tricky:cu-scan',
    userAgent: 'Mozilla/5.0 (compatible; cu-scan/1)',
  },
];

function buildEntry({ label, userAgent }) {
  const deviceWithScreen = {};
  for (const screen of SCREENS) {
    deviceWithScreen[screen] = getDevice(userAgent, screen);
  }

  return {
    label,
    userAgent,
    isbot: isBot(userAgent),
    browser: browserName(userAgent),
    os: detectOS(userAgent),
    device: getDevice(userAgent, ''),
    deviceWithScreen,
  };
}

function packageVersion(name) {
  const pkg = JSON.parse(
    fs.readFileSync(path.join(NODE_MODULES, name, 'package.json'), 'utf8'),
  );
  return pkg.version;
}

function main() {
  const entries = UAS.map(buildEntry);
  const botCount = entries.filter(e => e.isbot).length;

  const stats = {
    total: entries.length,
    bots: botCount,
    nonBots: entries.length - botCount,
  };

  const corpus = {
    generatedBy: 'scripts/gen-ua-corpus.mjs',
    description:
      'Ground truth for umami ingestion UA handling: isbot gate + detect-browser browser/os + ua-parser-js device with umami laptop rule.',
    packages: {
      'detect-browser': packageVersion('detect-browser'),
      isbot: packageVersion('isbot'),
      'ua-parser-js': packageVersion('ua-parser-js'),
    },
    screens: SCREENS,
    getDeviceRule:
      "UAParser(ua).device.type || 'desktop'; if type==='desktop' && screen && screen.split('x')[0] <= 1920 -> 'laptop'",
    stats,
    entries,
  };

  fs.mkdirSync(path.dirname(OUT_FILE), { recursive: true });
  fs.writeFileSync(OUT_FILE, JSON.stringify(corpus, null, 2) + '\n', 'utf8');

  console.log(`wrote ${OUT_FILE}`);
  console.log(`entries: ${stats.total}  bots: ${stats.bots}  non-bots: ${stats.nonBots}`);
}

main();
