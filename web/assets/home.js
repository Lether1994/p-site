/* Welcome page: click .hs-copy to copy WeChat / QQ / other contact values. */
(function(){
  function getToast(){
    var el = document.getElementById('hsToast');
    if(!el){ el = document.createElement('div'); el.id = 'hsToast'; el.className = 'hs-toast'; el.setAttribute('role','status'); document.body.appendChild(el); }
    return el;
  }
  function showToast(msg){
    var el = getToast();
    el.textContent = msg;
    el.classList.add('show');
    clearTimeout(el._t);
    el._t = setTimeout(function(){ el.classList.remove('show'); }, 1700);
  }
  function copyText(text){
    if(navigator.clipboard && window.isSecureContext){
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function(resolve, reject){
      var ta = document.createElement('textarea');
      ta.value = text; ta.setAttribute('readonly','');
      ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0';
      document.body.appendChild(ta);
      ta.select(); ta.setSelectionRange(0, ta.value.length);
      try { document.execCommand('copy'); resolve(); } catch(e){ reject(e); }
      document.body.removeChild(ta);
    });
  }
  document.addEventListener('click', function(e){
    var btn = e.target && e.target.closest ? e.target.closest('.hs-copy') : null;
    if(!btn) return;
    e.preventDefault();
    var val = btn.getAttribute('data-copy') || '';
    if(!val) return;
    copyText(val).then(function(){
      btn.classList.add('copied');
      setTimeout(function(){ btn.classList.remove('copied'); }, 1200);
      showToast('已复制：' + val);
    }).catch(function(){
      showToast('复制失败，请手动复制：' + val);
    });
  });
})();
