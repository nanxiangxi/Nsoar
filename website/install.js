// 下载页：安装命令 tabs（macOS/Linux ↔ Windows）+ 一键复制。
(function () {
  var tabs = document.querySelectorAll('.itab');
  var rows = document.querySelectorAll('.irow');
  if (!tabs.length) return;

  function show(os) {
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].classList.toggle('active', tabs[i].getAttribute('data-os') === os);
    }
    for (var j = 0; j < rows.length; j++) {
      var r = rows[j];
      if (r.getAttribute('data-os') === os) r.removeAttribute('hidden');
      else r.setAttribute('hidden', '');
    }
  }

  for (var i = 0; i < tabs.length; i++) {
    tabs[i].addEventListener('click', function () {
      show(this.getAttribute('data-os'));
    });
  }
  show(tabs[0].getAttribute('data-os'));

  function copyText(text, cb) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(cb, fallback);
    } else {
      fallback();
    }
    function fallback() {
      try {
        var ta = document.createElement('textarea');
        ta.value = text;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
        cb();
      } catch (e) {}
    }
  }

  document.addEventListener('click', function (ev) {
    var b = ev.target && ev.target.closest ? ev.target.closest('.icopy') : null;
    if (!b) return;
    var box = b.parentNode;
    var codeEl = box ? box.querySelector('.ibody') : null;
    var text = codeEl ? codeEl.textContent.trim() : '';
    copyText(text, function () {
      var old = b.textContent;
      b.textContent = '已复制';
      setTimeout(function () { b.textContent = old; }, 1200);
    });
  });
})();
