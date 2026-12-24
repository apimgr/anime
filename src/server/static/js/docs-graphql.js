(() => {
  const mount = document.getElementById('graphiql');
  if (!mount || !window.React || !window.ReactDOM || !window.GraphiQL) return;

  const fetcher = window.GraphiQL.createFetcher({ url: '/api/v1/server/graphql' });
  window.ReactDOM.render(
    window.React.createElement(window.GraphiQL, { fetcher }),
    mount
  );

  const labels = [
    mount.dataset.queryLabel,
    mount.dataset.variablesLabel,
    mount.dataset.responseLabel
  ];
  const syncTheme = () => {
    const theme = document.documentElement.className.match(/\btheme-(dark|light|auto)\b/)?.[1] || 'dark';
    const container = mount.querySelector('.graphiql-container');
    if (container) {
      container.classList.remove('theme-dark', 'theme-light', 'theme-auto');
      container.classList.add(`theme-${theme}`);
    }
  };
  const labelEditors = () => {
    const editors = mount.querySelectorAll('.graphiql-container textarea');
    editors.forEach((editor, index) => {
      if (labels[index] && !editor.hasAttribute('aria-label')) {
        editor.setAttribute('aria-label', labels[index]);
      }
    });
    syncTheme();
    if (editors.length >= labels.length) observer.disconnect();
  };
  const observer = new MutationObserver(labelEditors);
  observer.observe(mount, { childList: true, subtree: true });
  const themeObserver = new MutationObserver(syncTheme);
  themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
  labelEditors();
})();
