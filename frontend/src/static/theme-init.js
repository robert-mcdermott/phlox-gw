// Applies the saved theme before first paint. It is a separate file because the
// dashboard Content Security Policy does not allow inline scripts.
(() => {
  try {
    document.documentElement.setAttribute('data-theme', localStorage.getItem('phlox-gw-theme') || 'phlox-dark');
  } catch (_) {
    document.documentElement.setAttribute('data-theme', 'phlox-dark');
  }
})();
