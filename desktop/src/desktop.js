// Injected into the Meown UI by the desktop shell, so the web bundle carries no desktop code.
(() => {
  const call = (cmd, args) => window.__TAURI_INTERNALS__.invoke(cmd, args);

  // meown://invite/<code> links: the shell holds the code; the app opens /invite/<code> on load.
  window.__meownInvite = () => call('take_invite').then(code => {
    if (code) location.replace('/invite/' + encodeURIComponent(code));
  });
  if (!location.pathname.startsWith('/invite/')) window.__meownInvite();

  // Files and downloads (links that would open a tab) go to the system browser.
  document.addEventListener('click', e => {
    const a = e.target.closest && e.target.closest('a[target=_blank]');
    if (a && /^https?:/.test(a.href)) {
      e.preventDefault();
      call('plugin:opener|open_url', { url: a.href });
    }
  }, true);

  // The shell's Notification can't report clicks. Give each conversation (tag) a fixed id: the
  // shell sends it back when a notification is clicked, and the latest one's onclick runs.
  const Shell = window.Notification;
  if (Shell) {
    const ids = new Map(), latest = new Map();
    window.Notification = class {
      constructor(title, options = {}) {
        const tag = options.tag || title;
        if (!ids.has(tag)) ids.set(tag, ids.size + 1);
        const id = ids.get(tag);
        latest.set(id, this);
        new Shell(title, { ...options, id });
      }
      close() {}
      static requestPermission() { return Shell.requestPermission(); }
      static get permission() { return Shell.permission; }
      static set permission(p) { Shell.permission = p; }
    };
    window.__meownNotificationClick = id => {
      const n = latest.get(id);
      if (n && n.onclick) n.onclick();
    };
  }

  // Closing the window keeps Meown in the tray; Ctrl+Q quits.
  addEventListener('keydown', e => {
    if (e.ctrlKey && !e.shiftKey && e.key.toLowerCase() === 'q') call('quit');
  });

  // Offers a new version of the app. "Later" hides it until the app is next opened.
  const offerUpdate = version => {
    const box = document.createElement('div');
    box.className = 'modal desktop-update';
    box.setAttribute('role', 'status');
    box.style.cssText = 'position:fixed;left:12px;bottom:68px;width:256px;padding:12px;z-index:9;display:grid;gap:10px';
    const text = document.createElement('div');
    text.textContent = `Meown ${version} is ready to install.`;
    const row = document.createElement('div');
    row.style.cssText = 'display:flex;gap:8px';
    const button = (label, kind, onclick) => {
      const b = document.createElement('button');
      Object.assign(b, { textContent: label, className: kind, onclick });
      row.append(b);
    };
    button('Update', 'primary', () => {
      row.style.display = 'none';
      text.textContent = 'Updating… Meown restarts when it’s done.';
      call('install_update').catch(e => {
        console.warn('update failed:', e);
        text.textContent = 'The update didn’t install. ';
        const a = document.createElement('a');
        Object.assign(a, { textContent: 'Download it', className: 'link', target: '_blank',
          href: 'https://github.com/Status-Labs/meown/releases/latest' });
        text.append(a);
      });
    });
    button('Later', 'ghost', () => box.remove());
    box.append(text, row);
    document.body.append(box);
  };
  let checks;
  const checkUpdate = () => call('check_update').then(version => {
    if (version) { clearInterval(checks); offerUpdate(version); }
  });
  checks = setInterval(checkUpdate, 4 * 3600e3);
  setTimeout(checkUpdate, 5000);

  // The unread count, which the app keeps in the title as "(3) Meown", goes to the tray badge.
  let last = -1;
  const sync = () => {
    const n = Number((/^\((\d+)\)/.exec(document.title) || [])[1] || 0);
    if (n !== last) { last = n; call('set_unread', { count: n }); }
  };
  document.addEventListener('DOMContentLoaded', () => {
    new MutationObserver(sync).observe(document.head, { subtree: true, childList: true, characterData: true });
    sync();
  });
})();
