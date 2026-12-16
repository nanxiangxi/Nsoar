// Nsoar 文档站客户端搜索：读 window.NSOAR_SEARCH（search-index.js 生成）。
// 纯原生 JS，无依赖；结果链接按 <body data-root> 补站点根相对前缀。
(function () {
  var input = document.getElementById('q');
  var box = document.getElementById('results');
  if (!input || !box) return;
  var data = window.NSOAR_SEARCH || [];
  var root = document.body.getAttribute('data-root') || '';

  function esc(s) {
    return String(s).replace(/[&<>"]/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c];
    });
  }

  function run() {
    var q = input.value.trim().toLowerCase();
    if (!q) {
      box.classList.remove('open');
      box.innerHTML = '';
      return;
    }
    var out = [];
    for (var i = 0; i < data.length && out.length < 10; i++) {
      var e = data[i];
      var hay = (e.t + ' ' + e.x).toLowerCase();
      if (hay.indexOf(q) >= 0) {
        out.push(
          '<a class="result" href="' + root + e.u + '">' +
            '<b>' + esc(e.t) + '</b>' +
            '<span>' + esc(String(e.x).slice(0, 72)) + '</span>' +
          '</a>'
        );
      }
    }
    if (!out.length) {
      box.innerHTML = '<div class="empty">没有匹配到「' + esc(input.value) + '」</div>';
    } else {
      box.innerHTML = out.join('');
    }
    box.classList.add('open');
  }

  input.addEventListener('input', run);
  input.addEventListener('keydown', function (ev) {
    if (ev.key === 'Escape') {
      input.value = '';
      run();
    }
  });
  document.addEventListener('click', function (ev) {
    if (ev.target !== input && !box.contains(ev.target)) {
      box.classList.remove('open');
    }
  });
})();

// Ctrl/Cmd + K 聚焦搜索框
(function () {
  var input = document.getElementById('q');
  if (!input) return;
  document.addEventListener('keydown', function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === 'k' || ev.key === 'K')) {
      ev.preventDefault();
      input.focus();
      input.select();
    }
  });
})();
