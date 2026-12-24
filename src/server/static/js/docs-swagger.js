(() => {
  const mount = document.getElementById('swagger-ui');
  if (!mount || typeof window.SwaggerUIBundle !== 'function') return;

  window.SwaggerUIBundle({
    url: '/api/v1/server/swagger',
    dom_id: '#swagger-ui',
    deepLinking: true,
    displayRequestDuration: true,
    filter: true,
    presets: [window.SwaggerUIBundle.presets.apis, window.SwaggerUIStandalonePreset],
    layout: 'StandaloneLayout',
    docExpansion: 'list',
    tryItOutEnabled: true
  });

  const syncTheme = () => {
    const theme = document.documentElement.className.match(/\btheme-(dark|light|auto)\b/)?.[1] || 'dark';
    const root = mount.querySelector('.swagger-ui');
    if (root) {
      root.classList.remove('theme-dark', 'theme-light', 'theme-auto');
      root.classList.add(`theme-${theme}`);
    }
  };
  const labelInputs = () => {
    const inputs = mount.querySelectorAll('input');
    inputs.forEach((input) => {
      if (input.labels?.length || input.getAttribute('aria-label') || input.getAttribute('aria-labelledby')) return;
      input.setAttribute('aria-label', input.placeholder.trim() || mount.dataset.filterLabel);
    });
    syncTheme();
  };
  const observer = new MutationObserver(labelInputs);
  observer.observe(mount, { childList: true, subtree: true });
  const themeObserver = new MutationObserver(syncTheme);
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
  labelInputs();
})();
