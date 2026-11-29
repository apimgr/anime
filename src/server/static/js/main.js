/**
 * Anime Quotes API - Main JavaScript
 * Vanilla JavaScript enhancements for toasts, modals, and API helpers
 */

// ============================================
// Toast Notifications
// ============================================

/**
 * Show a toast notification
 * @param {string} message - The message to display
 * @param {string} type - Type of toast: 'info', 'success', 'warning', 'error'
 * @param {number} duration - How long to show the toast (ms)
 */
function showToast(message, type = 'info', duration = 3000) {
  const container = document.getElementById('toast-container');
  if (!container) return;

  const toast = document.createElement('div');
  toast.className = `toast ${type}`;

  const icons = {
    success: '✓',
    error: '✕',
    warning: '⚠',
    info: 'ℹ'
  };

  const icon = document.createElement('span');
  icon.className = 'toast-icon';
  icon.setAttribute('aria-hidden', 'true');
  icon.textContent = icons[type] || icons.info;
  const text = document.createElement('span');
  text.className = 'toast-message';
  text.textContent = message;
  const close = document.createElement('button');
  close.className = 'toast-close';
  close.type = 'button';
  close.dataset.action = 'close-toast';
  close.setAttribute('aria-label', document.documentElement.dataset.closeNotification);
  close.textContent = '×';
  close.addEventListener('click', () => toast.remove());
  toast.append(icon, text, close);

  container.appendChild(toast);

  setTimeout(() => {
    toast.classList.add('toast-dismissed');
    setTimeout(() => toast.remove(), 300);
  }, duration);
}

// ============================================
// Modal Dialogs
// ============================================

/**
 * Show a modal dialog
 * @param {string} title - Modal title
 * @param {string} content - Plain-text modal content
 * @param {string} modalId - Optional modal ID
 */
function showModal(title, content, modalId = 'dynamic-modal') {
  const existingModal = document.getElementById(modalId);
  if (existingModal) {
    existingModal.remove();
  }

  const modal = document.createElement('div');
  modal.id = modalId;
  modal.className = 'modal active';
  modal.setAttribute('role', 'dialog');
  modal.setAttribute('aria-modal', 'true');
  modal.setAttribute('aria-label', title);
  modal.returnFocus = document.activeElement;
  const backdrop = document.createElement('div');
  backdrop.className = 'modal-backdrop';
  backdrop.dataset.closeModal = modalId;
  const panel = document.createElement('div');
  panel.className = 'modal-content';
  const header = document.createElement('div');
  header.className = 'modal-header';
  const heading = document.createElement('h2');
  heading.textContent = title;
  const close = document.createElement('button');
  close.className = 'modal-close';
  close.type = 'button';
  close.dataset.closeModal = modalId;
  close.setAttribute('aria-label', document.documentElement.dataset.closeDialog);
  close.textContent = '×';
  header.append(heading, close);
  const body = document.createElement('div');
  body.className = 'modal-body';
  body.textContent = content;
  panel.append(header, body);
  modal.append(backdrop, panel);

  let container = document.getElementById('modal-container');
  if (!container) {
    container = document.createElement('div');
    container.id = 'modal-container';
    document.body.appendChild(container);
  }
  container.appendChild(modal);
  close.focus();
  modal.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      closeModal(modalId);
      return;
    }
    if (event.key !== 'Tab') return;
    const focusable = modal.querySelectorAll('button:not([disabled]), a[href], input:not([disabled]), [tabindex]:not([tabindex="-1"])');
    if (!focusable.length) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  });
}

/**
 * Close a modal dialog
 * @param {string} modalId - Modal ID to close
 */
function closeModal(modalId = 'dynamic-modal') {
  const modal = document.getElementById(modalId);
  if (modal) {
    modal.classList.remove('active');
    setTimeout(() => {
      modal.remove();
      modal.returnFocus?.focus();
    }, 300);
  }
}

// ============================================
// API Helpers
// ============================================

/**
 * Make a GET request to the API
 * @param {string} endpoint - API endpoint
 * @returns {Promise<any>} - Response data
 */
async function apiGet(endpoint) {
  try {
    const response = await fetchWithTimeout(endpoint);
    if (!response.ok) {
      throw new Error(`HTTP error ${response.status}`);
    }
    const payload = await response.json();
    return payload && payload.ok === true ? payload.data : payload;
  } catch (error) {
    showToast(document.documentElement.dataset.apiError, 'error');
    throw error;
  }
}

/**
 * Make a POST request to the API
 * @param {string} endpoint - API endpoint
 * @param {object} data - Data to send
 * @returns {Promise<any>} - Response data
 */
async function apiPost(endpoint, data) {
  try {
    const response = await fetchWithTimeout(endpoint, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
      },
      body: JSON.stringify(data),
    });
    if (!response.ok) {
      throw new Error(`HTTP error ${response.status}`);
    }
    return await response.json();
  } catch (error) {
    showToast(document.documentElement.dataset.apiError, 'error');
    throw error;
  }
}

// ============================================
// Quote Utilities
// ============================================

/**
 * Fetch and display a random quote
 */
async function getRandomQuote() {
  try {
    const quote = await apiGet('/api/v1/random');
    displayQuote(quote);
    showToast(document.documentElement.dataset.newQuote, 'success', 2000);
  } catch (error) {
    console.error('Failed to fetch random quote:', error);
  }
}

/**
 * Display a quote in the quote container
 * @param {object} quote - Quote object with anime, character, and quote properties
 */
function displayQuote(quote) {
  const quoteText = document.getElementById('quote-text');
  const quoteCharacter = document.getElementById('quote-character');
  const quoteAnime = document.getElementById('quote-anime');

  if (quoteText) quoteText.textContent = quote.quote;
  if (quoteCharacter) quoteCharacter.textContent = quote.character;
  if (quoteAnime) quoteAnime.textContent = quote.anime;
}

/**
 * Copy quote to clipboard
 */
function copyQuote() {
  const quoteText = document.getElementById('quote-text');
  const quoteCharacter = document.getElementById('quote-character');
  const quoteAnime = document.getElementById('quote-anime');

  if (quoteText && quoteCharacter && quoteAnime && navigator.clipboard) {
    const text = `"${quoteText.textContent}" - ${quoteCharacter.textContent}, ${quoteAnime.textContent}`;
    navigator.clipboard.writeText(text).then(() => {
      showToast(document.documentElement.dataset.quoteCopied, 'success', 2000);
    }).catch(() => {
      showToast(document.documentElement.dataset.copyFailed, 'error');
    });
  } else if (quoteText && quoteCharacter && quoteAnime) {
    showToast(document.documentElement.dataset.copyFailed, 'error');
  }
}

async function fetchWithTimeout(resource, options = {}) {
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 30000);
  try {
    const response = await fetch(resource, { ...options, signal: controller.signal });
    const currentBuild = document.documentElement.dataset.buildStamp;
    const responseBuild = response.headers.get('X-Build');
    if (responseBuild && currentBuild && responseBuild !== currentBuild) {
      showUpdateNotification();
    }
    return response;
  } finally {
    window.clearTimeout(timeout);
  }
}

function hasDirtyForms() {
  return Boolean(document.querySelector('form[data-pwa-dirty="true"]'));
}

let updateAccepted = false;
let updateReloading = false;
let updateBanner;
let pendingInstallPrompt;

function showUpdateNotification() {
  if (updateBanner || !document.body) return;
  updateBanner = document.createElement('aside');
  updateBanner.className = 'pwa-update-banner';
  updateBanner.setAttribute('aria-live', 'polite');
  const message = document.createElement('p');
  message.textContent = document.documentElement.dataset.updateAvailable;
  const update = document.createElement('button');
  update.type = 'button';
  update.className = 'btn btn-primary';
  update.textContent = document.documentElement.dataset.updateNow;
  update.addEventListener('click', updateApp);
  const later = document.createElement('button');
  later.type = 'button';
  later.className = 'btn btn-secondary';
  later.textContent = document.documentElement.dataset.updateLater;
  later.addEventListener('click', () => {
    updateBanner?.remove();
    updateBanner = null;
  });
  updateBanner.append(message, update, later);
  document.body.append(updateBanner);
}

function reloadAfterUpdate() {
  if (updateReloading) return;
  updateReloading = true;
  window.location.reload();
}

async function updateApp() {
  if (hasDirtyForms()) {
    showToast(document.documentElement.dataset.updateDirty, 'warning', 5000);
    return;
  }
  updateAccepted = true;
  try {
    const registration = await navigator.serviceWorker.ready;
    if (registration.waiting) {
      registration.waiting.postMessage({ type: 'SKIP_WAITING' });
      window.setTimeout(reloadAfterUpdate, 5000);
    } else {
      reloadAfterUpdate();
    }
  } catch {
    reloadAfterUpdate();
  }
}

function isInstalledPWA() {
  return window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
}

function initializeInstallPrompt() {
  const button = document.getElementById('install-app');
  if (!button || isInstalledPWA()) return;
  const ios = /iPad|iPhone|iPod/.test(navigator.userAgent)
    || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  if (ios) button.hidden = false;
  button.addEventListener('click', async () => {
    if (!pendingInstallPrompt) {
      showModal(document.documentElement.dataset.installApp, document.documentElement.dataset.installIOSHelp);
      return;
    }
    pendingInstallPrompt.prompt();
    try {
      await pendingInstallPrompt.userChoice;
    } catch {
      showToast(document.documentElement.dataset.apiError, 'error');
    } finally {
      pendingInstallPrompt = null;
      button.hidden = true;
    }
  });
  window.addEventListener('beforeinstallprompt', (event) => {
    event.preventDefault();
    pendingInstallPrompt = event;
    button.hidden = false;
  });
  window.addEventListener('appinstalled', () => {
    pendingInstallPrompt = null;
    button.hidden = true;
  });
}

function storeOfflineStrings() {
  if (!('caches' in window)) return;
  const documentElement = document.documentElement;
  const strings = {
    lang: documentElement.lang,
    dir: documentElement.dir,
    title: documentElement.dataset.offlineTitle,
    heading: documentElement.dataset.offlineHeading,
    message: documentElement.dataset.offlineMessage,
    recoveryTitle: documentElement.dataset.recoveryTitle,
    recoveryDescription: documentElement.dataset.recoveryDescription,
    recoveryReload: documentElement.dataset.recoveryReload
  };
  const profile = {
    type: 'SET_OFFLINE_PROFILE',
    cacheKey: documentElement.dataset.offlineCacheKey,
    lang: strings.lang,
    dir: strings.dir
  };
  navigator.serviceWorker?.controller?.postMessage(profile);
  const stringsURL = '/offline-strings.json?lang=' + encodeURIComponent(strings.lang) + '&dir=' + encodeURIComponent(strings.dir);
  caches.open('anime-offline-strings')
    .then((cache) => cache.put(stringsURL, new Response(JSON.stringify(strings), {
      headers: { 'Content-Type': 'application/json' }
    })))
    .catch(() => {});
}

async function registerServiceWorker() {
  if (!('serviceWorker' in navigator)) return;
  try {
    const registration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
    navigator.serviceWorker.addEventListener('controllerchange', () => {
      storeOfflineStrings();
      if (updateAccepted) reloadAfterUpdate();
    });
    if (registration.waiting && navigator.serviceWorker.controller) showUpdateNotification();
    registration.addEventListener('updatefound', () => {
      const worker = registration.installing;
      worker?.addEventListener('statechange', () => {
        if (worker.state === 'installed' && navigator.serviceWorker.controller) showUpdateNotification();
      });
    });
    window.setInterval(() => registration.update().catch(() => {}), 60 * 60 * 1000);
  } catch {
    // The server-rendered application remains fully usable without a service worker.
  }
}

// ============================================
// Keyboard Shortcuts
// ============================================

/**
 * Handle keyboard shortcuts
 */
document.addEventListener('keydown', (e) => {
  const menuToggle = document.getElementById('nav-toggle');
  if (e.key === 'Escape' && menuToggle?.checked) {
    e.preventDefault();
    menuToggle.checked = false;
    menuToggle.dispatchEvent(new Event('change', { bubbles: true }));
    menuToggle.focus();
    return;
  }

  // Space bar for new quote (on homepage)
  if (e.code === 'Space' && e.target.tagName !== 'INPUT' && e.target.tagName !== 'TEXTAREA') {
    const getQuoteBtn = document.getElementById('get-quote-btn');
    if (getQuoteBtn) {
      e.preventDefault();
      getRandomQuote();
    }
  }
});

// ============================================
// Initialization
// ============================================

const bootTimer = window.setTimeout(async () => {
  let recovered = false;
  try {
    recovered = sessionStorage.getItem('anime_recovered') === '1';
    if (!recovered) sessionStorage.setItem('anime_recovered', '1');
  } catch {
    recovered = true;
  }
  if (!recovered) {
    const cleanup = [];
    try {
      if ('serviceWorker' in navigator) {
        cleanup.push(navigator.serviceWorker.getRegistrations().then((registrations) =>
          Promise.allSettled(registrations.map((registration) => registration.unregister()))));
      }
    } catch {
      cleanup.push(Promise.resolve());
    }
    try {
      if ('caches' in window) {
        cleanup.push(window.caches.keys().then((names) =>
          Promise.allSettled(names.map((name) => window.caches.delete(name)))));
      }
    } catch {
      cleanup.push(Promise.resolve());
    }
    await Promise.allSettled(cleanup);
    window.location.reload();
    return;
  }

  let strings = {
    title: 'Page could not start',
    description: 'The page could not recover automatically. Reload to try again.',
    reload: 'Reload'
  };
  try {
    const cache = await window.caches.open('anime-offline-strings');
    const lang = document.documentElement.lang;
    const dir = document.documentElement.dir;
    const stored = await cache.match('/offline-strings.json?lang=' + encodeURIComponent(lang) + '&dir=' + encodeURIComponent(dir));
    if (stored) {
      const offline = await stored.json();
      strings = {
        title: offline.recoveryTitle || strings.title,
        description: offline.recoveryDescription || strings.description,
        reload: offline.recoveryReload || strings.reload
      };
    }
  } catch {
    // The English fallback keeps recovery available when browser storage is unavailable.
  }
  document.body.replaceChildren();
  const main = document.createElement('main');
  const title = document.createElement('h1');
  const description = document.createElement('p');
  const reload = document.createElement('a');
  main.className = 'container container-sm section-card';
  title.textContent = strings.title;
  description.textContent = strings.description;
  reload.textContent = strings.reload;
  reload.href = window.location.href;
  reload.className = 'btn btn-primary';
  main.append(title, description, reload);
  document.body.append(main);
}, 10000);

/**
 * Initialize the application
 */
document.addEventListener('DOMContentLoaded', () => {
  window.clearTimeout(bootTimer);
  try {
    sessionStorage.removeItem('anime_recovered');
  } catch {
    // Session storage is optional; the page remains usable without it.
  }
  storeOfflineStrings();
  initializeInstallPrompt();
  registerServiceWorker();
  document.addEventListener('input', (event) => {
    const form = event.target.closest('form');
    if (form) form.dataset.pwaDirty = 'true';
  });
  document.addEventListener('change', (event) => {
    const form = event.target.closest('form');
    if (form) form.dataset.pwaDirty = 'true';
  });
  document.addEventListener('submit', (event) => {
    const form = event.target.closest('form');
    if (form) delete form.dataset.pwaDirty;
  });
  const menuToggle = document.getElementById('nav-toggle');
  const menuPanel = document.getElementById('nav-panel');
  const menuButton = document.querySelector('.nav-toggle');
  if (menuPanel) menuPanel.inert = !menuToggle?.checked;
  document.addEventListener('keydown', (event) => {
    if (!menuToggle?.checked) return;
    if (event.key !== 'Tab' || !menuPanel) return;
    const focusable = menuPanel.querySelectorAll('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])');
    if (!focusable.length) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    } else if (!menuPanel.contains(document.activeElement)) {
      event.preventDefault();
      (event.shiftKey ? last : first).focus();
    }
  });
  menuToggle?.addEventListener('change', () => {
    if (menuPanel) menuPanel.inert = !menuToggle.checked;
    menuButton?.setAttribute('aria-expanded', String(menuToggle.checked));
    if (menuToggle.checked) menuPanel?.querySelector('a')?.focus();
    else menuToggle?.focus();
  });
  const updateMenuOverflow = () => {
    const nav = document.querySelector('.nav-links');
    const bounds = nav?.getBoundingClientRect();
    const overflow = nav && bounds && (nav.scrollWidth > nav.clientWidth || bounds.left < 0 || bounds.right > document.documentElement.clientWidth);
    document.documentElement.classList.toggle('nav-collapsed', window.innerWidth >= 768 && Boolean(overflow));
  };
  updateMenuOverflow();
  window.addEventListener('resize', updateMenuOverflow);
  document.querySelectorAll('[data-action]').forEach((control) => {
    control.addEventListener('click', () => {
      switch (control.dataset.action) {
        case 'random-quote': getRandomQuote(); break;
        case 'copy-quote': copyQuote(); break;
        case 'copy-text': {
          const target = document.getElementById(control.dataset.copyTarget);
          if (target && navigator.clipboard) {
            navigator.clipboard.writeText(target.value || target.textContent || '').then(() => {
              showToast(document.documentElement.dataset.copyComplete, 'success', 2000);
            }).catch(() => {
              showToast(document.documentElement.dataset.copyFailed, 'error');
            });
          } else {
            showToast(document.documentElement.dataset.copyFailed, 'error');
          }
          break;
        }
      }
    });
  });
  document.addEventListener('click', (event) => {
    const closeControl = event.target.closest('[data-close-modal]');
    if (closeControl) closeModal(closeControl.dataset.closeModal);
  });

  const queryForm = document.querySelector('[data-query-form]');
  if (queryForm) {
    queryForm.addEventListener('submit', async (event) => {
      event.preventDefault();
      const query = document.getElementById('query').value;
      const result = document.getElementById('result');
      try {
        const response = await fetchWithTimeout('/api/graphql', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ query }),
        });
        result.textContent = JSON.stringify(await response.json(), null, 2);
      } catch {
        result.textContent = document.documentElement.dataset.queryFailed;
      }
    });
  }

  // Log initialization
  console.log('Anime Quotes API - Frontend initialized');
});
