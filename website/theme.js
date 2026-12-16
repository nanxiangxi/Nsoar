// 暗色模式切换 + 侧栏当前页高亮。
(function () {
  var root = document.documentElement;
  var btn = document.getElementById('theme');
  var KEY = 'nsoar-theme';

  function apply(dark) {
    if (dark) root.classList.add('dark');
    else root.classList.remove('dark');
    if (btn) {
      var dl = btn.getAttribute('data-dark') || 'Dark';
      var ll = btn.getAttribute('data-light') || 'Light';
      btn.textContent = dark ? ll : dl;
    }
  }

  var saved = null;
  try { saved = localStorage.getItem(KEY); } catch (e) { saved = null; }
  var dark = saved === 'dark';
  if (saved === null && window.matchMedia) {
    dark = window.matchMedia('(prefers-color-scheme: dark)').matches;
  }
  apply(dark);

  if (btn) {
    btn.addEventListener('click', function () {
      dark = !root.classList.contains('dark');
      apply(dark);
      try { localStorage.setItem(KEY, dark ? 'dark' : 'light'); } catch (e) {}
    });
  }

  // 当前页在侧栏里高亮
  var here = decodeURI(location.pathname);
  var links = document.querySelectorAll('.sidebar a');
  for (var i = 0; i < links.length; i++) {
    var a = links[i];
    if (!a.href) continue;
    try {
      if (decodeURI(new URL(a.href, location.href).pathname) === here) {
        a.classList.add('active');
      }
    } catch (e) {}
  }
})();

// 点击外部关闭语言下拉（<details class="langmenu">）
(function () {
  var menus = document.querySelectorAll('details.langmenu');
  if (!menus.length) return;
  document.addEventListener('click', function (ev) {
    for (var i = 0; i < menus.length; i++) {
      var m = menus[i];
      if (m.open && !m.contains(ev.target)) m.open = false;
    }
  });
})();
