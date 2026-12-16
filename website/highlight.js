// Nsoar 文档站语法高亮：对 pre > code 做轻量词法着色（无依赖）。
// 支持 language-nsr / language-bash / language-ini；其它语言不着色。
(function () {
  var NSR_KW = [
    '_', 'if', 'else', 'switch', 'select', 'case', 'default', 'for', 'break',
    'continue', 'in', 'match', 'package', 'impt', 'type', 'struct', 'enum',
    'interface', 'impl', 'fn', 'intrinsic', 'extern', 'embed', 'linkname',
    'val', 'mut', 'thread_local', 'thread_local_as', 'defer', 'spawn',
    'scope', 'try_scope', 'unsafe', 'nil', 'true', 'false'
  ];
  var NSR_TYPE = ['i8', 'i16', 'i32', 'i64', 'i128', 'u8', 'u16', 'u32', 'u64',
    'u128', 'f32', 'f64', 'bool', 'string', 'ptr'];
  var BASH_KW = ['if', 'then', 'else', 'elif', 'fi', 'for', 'in', 'do', 'done',
    'while', 'until', 'case', 'esac', 'function', 'export', 'local', 'return'];

  function esc(s) {
    return String(s).replace(/[&<>"]/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c];
    });
  }
  function span(cls, text) {
    return '<span class="tok-' + cls + '">' + esc(text) + '</span>';
  }

  function highlightNsr(src) {
    var out = '';
    var i = 0;
    var n = src.length;
    while (i < n) {
      var ch = src[i];
      // 注释：// 与 /* */
      if (ch === '/' && src[i + 1] === '/') {
        var j = src.indexOf('\n', i);
        if (j < 0) j = n;
        out += span('c', src.slice(i, j));
        i = j;
        continue;
      }
      if (ch === '/' && src[i + 1] === '*') {
        var jb = src.indexOf('*/', i + 2);
        if (jb < 0) jb = n - 2;
        out += span('c', src.slice(i, jb + 2));
        i = jb + 2;
        continue;
      }
      // 字符串 "..."
      if (ch === '"') {
        var j2 = i + 1;
        while (j2 < n && src[j2] !== '"') {
          if (src[j2] === '\\') j2++;
          j2++;
        }
        if (j2 >= n) j2 = n - 1;
        out += span('s', src.slice(i, j2 + 1));
        i = j2 + 1;
        continue;
      }
      // 数字
      if (ch >= '0' && ch <= '9' && !/[A-Za-z0-9_]/.test(src[i - 1] || '')) {
        var j3 = i;
        while (j3 < n && /[0-9a-fA-FxX._]/.test(src[j3])) j3++;
        out += span('n', src.slice(i, j3));
        i = j3;
        continue;
      }
      // 返回 / 产出关键字 r> 与 y>
      if ((ch === 'r' || ch === 'y') && src[i + 1] === '>' && !/[A-Za-z0-9_]/.test(src[i - 1] || '')) {
        out += span('k', src.slice(i, i + 2));
        i = i + 2;
        continue;
      }
      // 运算/标记：!>、=>、!=、==、<=、>=、&&、||、::、:=
      var two = src.slice(i, i + 2);
      if (two === '!>' || two === '=>' || two === '!=' || two === '==' ||
          two === '<=' || two === '>=' || two === '&&' || two === '||' ||
          two === '::' || two === ':=') {
        out += span('o', two);
        i = i + 2;
        continue;
      }
      // 挂起标记 ! 与单个运算符
      if (ch === '!') {
        out += span('o', ch);
        i = i + 1;
        continue;
      }
      // 标识符 / 关键字 / 类型 / 函数名
      if (/[A-Za-z_]/.test(ch)) {
        var j4 = i;
        while (j4 < n && /[A-Za-z0-9_]/.test(src[j4])) j4++;
        var w = src.slice(i, j4);
        if (NSR_KW.indexOf(w) >= 0) out += span('k', w);
        else if (NSR_TYPE.indexOf(w) >= 0) out += span('t', w);
        else if (src[j4] === '(') out += span('f', w);
        else out += esc(w);
        i = j4;
        continue;
      }
      out += esc(ch);
      i++;
    }
    return out;
  }

  function highlightBash(src) {
    var out = '';
    var i = 0;
    var n = src.length;
    while (i < n) {
      var ch = src[i];
      if (ch === '#') {
        var j = src.indexOf('\n', i);
        if (j < 0) j = n;
        out += span('c', src.slice(i, j));
        i = j;
        continue;
      }
      if (ch === '"' || ch === "'") {
        var q = ch;
        var j2 = i + 1;
        while (j2 < n && src[j2] !== q) {
          if (q === '"' && src[j2] === '\\') j2++;
          j2++;
        }
        if (j2 >= n) j2 = n - 1;
        out += span('s', src.slice(i, j2 + 1));
        i = j2 + 1;
        continue;
      }
      if (/[A-Za-z_]/.test(ch)) {
        var j4 = i;
        while (j4 < n && /[A-Za-z0-9_-]/.test(src[j4])) j4++;
        var w = src.slice(i, j4);
        if (BASH_KW.indexOf(w) >= 0) out += span('k', w);
        else if (w === 'nsoar' || src[j4] === '(') out += span('f', w);
        else out += esc(w);
        i = j4;
        continue;
      }
      out += esc(ch);
      i++;
    }
    return out;
  }

  function highlightIni(src) {
    var out = '';
    var lines = src.split('\n');
    for (var li = 0; li < lines.length; li++) {
      var line = lines[li];
      if (li > 0) out += '\n';
      if (line.charAt(0) === '#' || line.charAt(0) === ';') {
        out += span('c', line);
        continue;
      }
      if (line.charAt(0) === '[') {
        out += span('t', line);
        continue;
      }
      var eq = line.indexOf('=');
      if (eq >= 0) {
        out += span('k', line.slice(0, eq));
        out += esc(line.slice(eq, eq + 1));
        out += span('s', line.slice(eq + 1));
      } else {
        out += esc(line);
      }
    }
    return out;
  }

  var codes = document.querySelectorAll('pre code');
  for (var k = 0; k < codes.length; k++) {
    var el = codes[k];
    var cls = el.className || '';
    var src = el.textContent;
    if (cls.indexOf('language-nsr') >= 0) {
      el.innerHTML = highlightNsr(src);
    } else if (cls.indexOf('language-bash') >= 0 || cls.indexOf('language-sh') >= 0) {
      el.innerHTML = highlightBash(src);
    } else if (cls.indexOf('language-ini') >= 0) {
      el.innerHTML = highlightIni(src);
    }
  }
})();
