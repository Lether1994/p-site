/* Shared knowledge-base helpers + file previewer.
   Reused by public kb.html and the admin knowledge-base module:
   - file type icons / labels / sizes
   - renderFilePreview(host, {url, ext, title, dlUrl}) for images, text, PDF.js
     and @silurus/ooxml (docx/xlsx/xlsm/pptx). Call KBViewer.destroyViewer()
     before switching documents. */
(function(){
  function esc(s){
    return String(s == null ? '' : s).replace(/[&<>"']/g, function(c){
      return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c];
    });
  }
  function fmtSize(n){
    n = Number(n || 0);
    if(!n) return '';
    if(n < 1024) return n + ' B';
    if(n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1024 / 1024).toFixed(1) + ' MB';
  }
  function fileExt(d){
    return (d && d.file && d.file.ext) ? String(d.file.ext).toLowerCase() : '';
  }
  function fileKind(ext){
    ext = String(ext || '').toLowerCase();
    if(ext === '.pdf') return 'pdf';
    if(ext === '.docx') return 'doc';
    if(ext === '.xlsx' || ext === '.xlsm') return 'sheet';
    if(ext === '.pptx') return 'ppt';
    if(ext === '.png' || ext === '.jpg' || ext === '.jpeg' || ext === '.gif' || ext === '.webp') return 'img';
    if(ext === '.txt' || ext === '.csv' || ext === '.json') return 'txt';
    return 'other';
  }
  function fileExtLabel(ext){
    ext = String(ext || '').toLowerCase();
    if(ext === '.pdf') return 'PDF';
    if(ext === '.docx') return 'DOC';
    if(ext === '.xlsx' || ext === '.xlsm') return 'XLS';
    if(ext === '.pptx') return 'PPT';
    if(ext === '.png' || ext === '.jpg' || ext === '.jpeg' || ext === '.gif' || ext === '.webp') return 'IMG';
    if(ext === '.txt') return 'TXT';
    if(ext === '.csv') return 'CSV';
    if(ext === '.json') return 'JSON';
    return 'FILE';
  }
  function fileKindName(ext){
    ext = String(ext || '').toLowerCase();
    if(ext === '.pdf') return 'PDF';
    if(ext === '.docx') return 'Word';
    if(ext === '.xlsx' || ext === '.xlsm') return 'Excel';
    if(ext === '.pptx') return 'PPT';
    if(ext === '.png' || ext === '.jpg' || ext === '.jpeg' || ext === '.gif' || ext === '.webp') return '图片';
    if(ext === '.txt') return 'TXT';
    if(ext === '.csv') return 'CSV';
    if(ext === '.json') return 'JSON';
    return (ext || '').replace(/^\./, '').toUpperCase() || '文件';
  }
  function fileIconHTML(d){
    if(!d || d.kind !== 'file') return '<span class="kb-fileic">MD</span>';
    var ext = fileExt(d);
    return '<span class="kb-fileic ' + fileKind(ext) + '">' + esc(fileExtLabel(ext)) + '</span>';
  }

  var seq = 0;
  var cleanupFn = null;
  var pdfjsLoading = null;

  function destroyViewer(){
    seq++;
    if(cleanupFn){
      try { cleanupFn(); } catch(e){}
      cleanupFn = null;
    }
  }
  function loadPdfJs(){
    if(window.pdfjsLib) return Promise.resolve(window.pdfjsLib);
    if(pdfjsLoading) return pdfjsLoading;
    pdfjsLoading = new Promise(function(resolve, reject){
      var s = document.createElement('script');
      s.src = '/assets/vendor/pdf.min.js';
      s.onload = function(){
        if(window.pdfjsLib){ pdfjsLib.GlobalWorkerOptions.workerSrc = '/assets/vendor/pdf.worker.min.js'; resolve(window.pdfjsLib); }
        else { pdfjsLoading = null; reject(new Error('pdfjs')); }
      };
      s.onerror = function(){ pdfjsLoading = null; reject(new Error('pdfjs')); };
      document.head.appendChild(s);
    });
    return pdfjsLoading;
  }
  // Paged PDF viewer: renders only the visible page on demand (big PDFs no longer
  // build one canvas per page up front), with prev/next, page jump and a 3-page cache.
  function mountPdf(host, url, mySeq, dlUrl){
    var pdfDoc = null, renderTask = null, cur = 1, total = 0, cache = [];
    var resizeTimer = null, destroyed = false;
    var mode = 'fit-page'; // 'fit-page' 整页完整显示 | 'fit-width' 页宽（纵向滚动）
    function applyMode(){
      var v = host.querySelector('.kb-pdf-viewer');
      if(!v) return;
      v.classList.toggle('fit-page', mode === 'fit-page');
      v.classList.toggle('fit-width', mode === 'fit-width');
      var mb = host.querySelector('[data-mode]');
      if(mb){ mb.textContent = mode === 'fit-page' ? '页宽显示' : '整页显示'; mb.title = mode === 'fit-page' ? '切到页宽，放大页面（整页展开，滚动页面阅读）' : '切到整页，一页完整显示'; }
      var st = host.querySelector('.kb-pdf-stage');
      if(st) st.scrollTop = 0;
    }
    function isLive(){ return mySeq === seq && !destroyed; }
    function fail(msg){
      if(!isLive()) return;
      host.innerHTML = '<div class="kb-download-box">' + esc(msg || 'PDF 预览加载失败，请下载原文件查看。') + '<br><a href="' + esc(dlUrl || url) + '" download>下载原文件</a></div>';
    }
    function setStage(html){
      var st = host.querySelector('.kb-pdf-stage');
      if(st) st.innerHTML = html;
    }
    function fitWidth(){
      var w = (host.clientWidth || 860) - 24;
      return Math.max(280, Math.min(1000, w));
    }
    function syncBar(){
      var bar = host.querySelector('.kb-pdf-bar');
      if(!bar) return;
      var prev = bar.querySelector('[data-nav="prev"]'), next = bar.querySelector('[data-nav="next"]');
      var inp = bar.querySelector('.kb-pdf-input'), tot = bar.querySelector('.kb-pdf-total');
      tot.textContent = String(total || 1);
      if(document.activeElement !== inp) inp.value = String(cur);
      if(prev) prev.disabled = cur <= 1;
      if(next) next.disabled = cur >= (total || 1);
      bar.style.display = ((total || 1) <= 1) ? 'none' : '';
    }
    function renderAt(n){
      if(!pdfDoc || !isLive()) return;
      n = Math.max(1, Math.min(total || 1, n | 0 || 1));
      cur = n;
      syncBar();
      var width = fitWidth();
      var dpr = Math.min(2, Math.max(1, window.devicePixelRatio || 1));
      var key = n + '@' + Math.round(width) + 'x' + dpr;
      for(var i = 0; i < cache.length; i++){
        if(cache[i].key === key){
          var st0 = host.querySelector('.kb-pdf-stage');
          if(st0){ st0.innerHTML = ''; st0.appendChild(cache[i].canvas); st0.scrollTop = 0; }
          return;
        }
      }
      if(renderTask){ try { renderTask.cancel(); } catch(e){} renderTask = null; }
      var stageNow = host.querySelector('.kb-pdf-stage');
      if(stageNow && !stageNow.querySelector('canvas')){
        stageNow.innerHTML = '<div class="kb-file-loading">正在渲染第 ' + n + ' 页…</div>';
      }
      var myN = n;
      pdfDoc.getPage(myN).then(function(page){
        if(!isLive() || myN !== cur) return;
        var base = page.getViewport({ scale: 1 });
        var vp = page.getViewport({ scale: (width / base.width) * dpr });
        var c = document.createElement('canvas');
        c.width = Math.floor(vp.width); c.height = Math.floor(vp.height);
        var task = page.render({ canvasContext: c.getContext('2d'), viewport: vp });
        renderTask = task;
        return task.promise.then(function(){
          if(renderTask === task) renderTask = null;
          if(!isLive() || myN !== cur) return;
          var st = host.querySelector('.kb-pdf-stage');
          if(!st) return;
          st.innerHTML = '';
          st.appendChild(c);
          st.scrollTop = 0;
          cache.push({ key: key, canvas: c });
          while(cache.length > 3){
            var old = cache.shift();
            try { old.canvas.width = old.canvas.height = 0; } catch(e){}
          }
        });
      }).catch(function(err){
        if(err && err.name === 'RenderingCancelledException') return;
        if(!isLive() || myN !== cur) return;
        if(window.console && console.warn) console.warn('pdf page render failed', err);
        setStage('<div class="kb-file-loading">第 ' + myN + ' 页渲染失败，请翻页重试或下载原文件。</div>');
      });
    }
    function onResize(){
      if(resizeTimer) clearTimeout(resizeTimer);
      resizeTimer = setTimeout(function(){
        resizeTimer = null;
        if(isLive() && pdfDoc) renderAt(cur);
      }, 160);
    }
    cleanupFn = function(){
      destroyed = true;
      if(resizeTimer){ clearTimeout(resizeTimer); resizeTimer = null; }
      window.removeEventListener('resize', onResize);
      if(renderTask){ try { renderTask.cancel(); } catch(e){} renderTask = null; }
      for(var i = 0; i < cache.length; i++){
        try { cache[i].canvas.width = cache[i].canvas.height = 0; } catch(e){}
      }
      cache = [];
      if(pdfDoc){ try { pdfDoc.destroy(); } catch(e){} pdfDoc = null; }
    };

    host.innerHTML = '<div class="kb-pdf-viewer">'
      + '<div class="kb-pdf-bar">'
      + '<button type="button" class="kb-pdf-btn" data-nav="prev">‹ 上一页</button>'
      + '<span class="kb-pdf-ind"><input class="kb-pdf-input" type="text" inputmode="numeric" aria-label="页码" value="1"> / <span class="kb-pdf-total">…</span> 页</span>'
      + '<button type="button" class="kb-pdf-btn" data-nav="next">下一页 ›</button>'
      + '<button type="button" class="kb-pdf-btn" data-mode title="切到页宽，放大页面（纵向滚动）">页宽显示</button>'
      + '</div>'
      + '<div class="kb-pdf-stage"><div class="kb-file-loading">正在加载 PDF…</div></div>'
      + '</div>';
    var bar = host.querySelector('.kb-pdf-bar');
    var inp = host.querySelector('.kb-pdf-input');
    bar.addEventListener('click', function(e){
      var mb = e.target && e.target.closest ? e.target.closest('[data-mode]') : null;
      if(mb){ mode = (mode === 'fit-page') ? 'fit-width' : 'fit-page'; applyMode(); return; }
      var b = e.target && e.target.closest ? e.target.closest('[data-nav]') : null;
      if(!b || b.disabled) return;
      renderAt(cur + (b.getAttribute('data-nav') === 'prev' ? -1 : 1));
    });
    function jump(){
      var v = parseInt(String(inp.value || '').replace(/[^0-9]/g, ''), 10);
      if(!v){ inp.value = String(cur); return; }
      renderAt(v);
    }
    inp.addEventListener('keydown', function(e){
      if(e.key === 'Enter'){ e.preventDefault(); jump(); inp.blur(); }
      else if(e.key === 'ArrowLeft'){ e.preventDefault(); renderAt(cur - 1); }
      else if(e.key === 'ArrowRight'){ e.preventDefault(); renderAt(cur + 1); }
    });
    inp.addEventListener('blur', jump);
    window.addEventListener('resize', onResize);
    applyMode();

    loadPdfJs().then(function(lib){ return lib.getDocument({ url: url }).promise; }).then(function(pdf){
      if(!isLive()){ try { pdf.destroy(); } catch(e){} return; }
      pdfDoc = pdf; total = pdf.numPages || 1; cur = 1;
      syncBar();
      renderAt(1);
    }).catch(function(err){
      if(!isLive()) return;
      if(window.console && console.warn) console.warn('pdf preview failed', err);
      fail();
    });
  }
  function mountOffice(host, url, ext, mySeq, dlUrl){
    var modName = ext === '.docx' ? 'docx' : (ext === '.pptx' ? 'pptx' : 'xlsx');
    import('/assets/vendor/ooxml/dist/' + modName + '.mjs').then(function(mod){
      if(mySeq !== seq) return null;
      if(modName === 'docx'){
        return mod.DocxDocument.load(url).then(function(doc){ return doc.waitUntilLayoutComplete().then(function(){ return { mod: mod, doc: doc, kind: 'doc' }; }); });
      }
      if(modName === 'pptx'){
        return mod.PptxPresentation.load(url).then(function(doc){ return doc.waitUntilLayoutComplete().then(function(){ return { mod: mod, doc: doc, kind: 'ppt' }; }); });
      }
      return mod.XlsxWorkbook.load(url).then(function(doc){ return { mod: mod, doc: doc, kind: 'sheet' }; });
    }).then(function(entry){
      if(!entry || mySeq !== seq) return;
      var stage = host.querySelector('.kb-office-stage');
      if(!stage) return;
      var tip = host.querySelector('.kb-office-tip');
      var dpr = Math.min(3, Math.max(2, window.devicePixelRatio || 1));
      var v;
      if(entry.kind === 'doc'){
        v = entry.mod.DocxScrollViewer.fromDocument(stage, entry.doc, { background:'#eef1f4', gap:14, enableTextSelection:true, dpr: dpr });
      } else if(entry.kind === 'ppt'){
        v = entry.mod.PptxScrollViewer.fromPresentation(stage, entry.doc, { background:'#eef1f4', gap:14, enableTextSelection:true, dpr: dpr });
      } else {
        v = entry.mod.XlsxViewer.fromWorkbook(stage, entry.doc);
      }
      cleanupFn = function(){ try { v.destroy(); } catch(e){} };
      if(tip && tip.parentNode) tip.parentNode.removeChild(tip);
    }).catch(function(err){
      if(mySeq !== seq) return;
      if(window.console && console.warn) console.warn('office preview failed', err);
      host.innerHTML = '<div class="kb-download-box">该文档在线预览失败（可能格式较旧或文件损坏）。请下载原文件查看。<br><a href="' + esc(dlUrl || url) + '" download>下载原文件</a></div>';
    });
  }

  // renderFilePreview(host, { url, ext, title, dlUrl })
  function renderFilePreview(host, opts){
    destroyViewer();
    var mySeq = seq;
    if(!host) return;
    var url = (opts && opts.url) || '';
    var ext = String((opts && opts.ext) || '').toLowerCase();
    var title = (opts && opts.title) || '';
    var dlUrl = (opts && opts.dlUrl) || url;
    if(!url){
      host.innerHTML = '<div class="kb-download-box">文件地址缺失，请重新上传文档。</div>';
      return;
    }
    var kind = fileKind(ext);
    if(kind === 'img'){
      host.innerHTML = '<img class="kb-file-img" src="' + esc(url) + '" alt="' + esc(title) + '">';
      return;
    }
    if(kind === 'txt'){
      host.innerHTML = '<div class="kb-file-loading">正在加载文本…</div>';
      fetch(url, { credentials: 'same-origin' }).then(function(r){ if(!r.ok) throw new Error(r.status); return r.text(); }).then(function(txt){
        if(mySeq !== seq) return;
        host.innerHTML = '<pre class="kb-file-text">' + esc(txt) + '</pre>';
      }).catch(function(){
        if(mySeq !== seq) return;
        host.innerHTML = '<div class="kb-download-box">文本加载失败。请下载原文件查看。<br><a href="' + esc(dlUrl) + '" download>下载原文件</a></div>';
      });
      return;
    }
    if(ext === '.pdf'){
      mountPdf(host, url, mySeq, dlUrl);
      return;
    }
    if(ext === '.docx' || ext === '.xlsx' || ext === '.xlsm' || ext === '.pptx'){
      host.innerHTML = '<div class="kb-office-view"><div class="kb-office-stage"><div class="kb-office-tip">正在渲染文档…</div></div></div>';
      mountOffice(host, url, ext, mySeq, dlUrl);
      return;
    }
    host.innerHTML = '<div class="kb-download-box">该格式暂不支持在线预览，请下载原文件查看。<br><a href="' + esc(dlUrl) + '" download>下载原文件</a></div>';
  }

  window.KBViewer = {
    esc: esc,
    fmtSize: fmtSize,
    fileExt: fileExt,
    fileKind: fileKind,
    fileExtLabel: fileExtLabel,
    fileKindName: fileKindName,
    fileIconHTML: fileIconHTML,
    renderFilePreview: renderFilePreview,
    destroyViewer: destroyViewer,
    loadPdfJs: loadPdfJs
  };
})();
