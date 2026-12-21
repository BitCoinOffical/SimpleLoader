(() => {
  const byID = id => document.getElementById(id);
  const dialog = byID('guide');
  const box = byID('guideBox');
  const next = byID('guideNext');
  const back = byID('guideBack');
  const sima = byID('sima');
  const picture = sima.querySelector('img');
  const demo = byID('demoSite');
  const share = byID('demoShare');
  const copy = byID('demoCopy');
  const spot = byID('guideSpot');
  const arrow = byID('guideArrow');
  const rows = byID('linkRows');
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)');
  const steps = [
    ['05_idea', 'Скопируй ссылку', 'Под видео нажми «Поделиться», затем «Копировать ссылку».'],
    ['01_laptop', 'Вставь ссылку сюда', 'Можно воспользоваться кнопкой «Вставить из буфера».', '.row-input-wrap'],
    ['10_checklist', 'Выбери формат', 'Оставь «Видео» или выбери MP3, если нужен только звук.', '.row-mode-select'],
    ['02_thumbs_up', 'Нужен отрывок?', 'В редакторе отметь начало и конец. Для целой записи пропусти этот шаг.', '.row-fragment-button'],
    ['04_cheering', 'Можно скачивать!', 'Нажми сюда для одного файла. «Скачать всё» соберёт несколько файлов в ZIP.', '.row-download-button']
  ];
  let step = 0;
  let vertical = true;
  let sample, target, savedScroll, animationFrame;
  let demoTimers = [];

  // The example stays local. It never writes to the clipboard or invokes the API.
  function stopDemo() {
    demoTimers.forEach(clearTimeout);
    demoTimers = [];
    demo.classList.remove('playing', 'copied');
  }

  function showMenu(open) {
    share.setAttribute('aria-expanded', String(open));
    copy.hidden = !open;
    copy.querySelector('span').textContent = 'Копировать ссылку';
  }

  function startDemo() {
    showMenu(reduced.matches);
    if (reduced.matches) return;
    demo.classList.add('playing');
    demoTimers.push(setTimeout(() => showMenu(true), 1100));
    demoTimers.push(setTimeout(() => {
      demo.classList.add('copied');
      copy.querySelector('span').textContent = 'Ссылка скопирована';
    }, 2550));
    demoTimers.push(setTimeout(() => {
      demo.classList.remove('copied');
      showMenu(true);
    }, 4200));
  }
  share.addEventListener('click', () => {
    stopDemo();
    showMenu(true);
    copy.focus({preventScroll: true});
  });
  copy.addEventListener('click', () => render(1));

  // Mirror the same responsive controls once a link would be ready. Keep
  // the real rows, pending jobs and any fragment selections untouched.
  function createSample() {
    const row = document.createElement('div');
    row.className = 'link-row tour-sample';
    row.inert = true;
    const main = rows.querySelector('.link-row-main').cloneNode(true);
    main.querySelector('.row-url-input').value = 'https://video.example/sunset';
    main.querySelector('.row-mode-select').value = 'video';
    const fragment = main.querySelector('.row-fragment-button');
    fragment.hidden = false;
    fragment.textContent = 'Выбрать фрагмент';
    main.querySelector('.retry-badge').hidden = true;
    main.querySelector('.row-download-button').textContent = 'Скачать видео';
    for (const control of main.querySelectorAll('button,select')) {
      control.disabled = false;
      control.classList.remove('is-progressing', 'has-determinate-progress');
      control.removeAttribute('style');
    }
    row.append(main);
    rows.before(row);
    return row;
  }

  function layout() {
    if (!dialog.open || step === 0 || !target) return;
    const width = dialog.clientWidth;
    const height = dialog.clientHeight;
    const bh = box.offsetHeight;
    const bw = box.offsetWidth;
    const initial = target.getBoundingClientRect();
    const gap = Math.min(98, Math.max(34, (height - bh - initial.height) * .22));
    const top = Math.max(8, Math.min(height * .34, height - bh - gap - initial.height - 18));
    window.scrollBy({top: initial.top - top, behavior: 'instant'});
    const rect = target.getBoundingClientRect();
    const cx = rect.left + rect.width / 2;
    const right = cx > width / 2;
    box.classList.toggle('on-right', right);
    const left = Math.max(10, Math.min(width - bw - 10, cx - bw * (right ? .78 : .22)));
    const y = Math.min(rect.bottom + gap, height - bh - 10);
    box.style.left = left + 'px';
    box.style.top = y + 'px';
    Object.assign(spot.style, {
      left: rect.left - 4 + 'px', top: rect.top - 4 + 'px',
      width: rect.width + 8 + 'px', height: rect.height + 8 + 'px'
    });
    const actor = box.querySelector('.sima-stage').getBoundingClientRect();
    const x0 = actor.left + actor.width / 2;
    const y0 = actor.top - 4;
    const x1 = cx;
    const y1 = rect.bottom + 14;
    const bend = Math.max(-35, Math.min(35, (x1 - x0) * .4 + (right ? -12 : 12)));
    const path = 'M' + x0 + ' ' + y0 + ' C' + (x0 + bend) + ' ' + (y0 - 20) +
      ' ' + x1 + ' ' + (y1 + 29) + ' ' + x1 + ' ' + y1;
    arrow.children[0].setAttribute('d', path);
    arrow.children[1].setAttribute('d', 'M' + (x1 - 7) + ' ' + (y1 + 9) + ' l7 -9 7 9');
    arrow.toggleAttribute('hidden', y0 <= y1 + 12);
  }

  function scheduleLayout() {
    cancelAnimationFrame(animationFrame);
    animationFrame = requestAnimationFrame(layout);
  }
  function render(index) {
    stopDemo();
    cleanup();
    step = index;
    const [image, title, text, selector] = steps[step];
    picture.src = '/sima/sima_' + image + '.png';
    byID('guideHeading').textContent = title;
    byID('guideText').textContent = text;
    byID('guideCount').textContent = (step + 1) + ' / ' + steps.length;
    byID('demoRange').hidden = step !== 3;
    next.textContent = step === steps.length - 1 ? 'Готово' : 'Дальше';
    back.hidden = step === 0;
    dialog.classList.toggle('is-intro', step === 0);
    box.classList.remove('on-right');
    demo.hidden = step !== 0;
    spot.hidden = step === 0;
    arrow.toggleAttribute('hidden', true);
    if (step < 2) {
      sample?.remove();
      sample = null;
    } else if (!sample) {
      sample = createSample();
    }
    if (step === 0) {
      box.style.removeProperty('left');
      box.style.removeProperty('top');
      startDemo();
    } else {
      target = (sample || rows).querySelector(selector);
      spot.setAttribute('aria-label', title + '. ' + next.textContent);
      layout();
      scheduleLayout();
    }
    next.focus({preventScroll:true});
  }
  byID('helpButton').addEventListener('click', () => {
    savedScroll = window.scrollY;
    document.documentElement.classList.add('tour-open');
    dialog.showModal();
    render(0);
  });
  function advance() {
    if (step < steps.length - 1) render(step + 1);
    else dialog.close('finish');
  }
  next.addEventListener('click', advance);
  spot.addEventListener('click', advance);
  back.addEventListener('click', () => { if (step > 0) render(step - 1); });
  byID('guideClose').addEventListener('click', () => dialog.close('skip'));
  dialog.addEventListener('cancel', () => { dialog.returnValue = 'skip'; });
  dialog.addEventListener('close', () => {
    stopDemo();
    cleanup();
    cancelAnimationFrame(animationFrame);
    sample?.remove();
    sample = target = null;
    document.documentElement.classList.remove('tour-open');
    if (dialog.returnValue === 'finish') {
      const field = rows.querySelector('.row-url-input');
      field.focus({preventScroll:true});
      field.scrollIntoView({block:'center', behavior:'instant'});
    } else window.scrollTo({top:savedScroll,behavior:'instant'});
    dialog.returnValue = '';
  });
  window.addEventListener('resize', scheduleLayout);
  new ResizeObserver(scheduleLayout).observe(box);
  function cleanup() {
    picture.getAnimations().forEach(a => a.cancel());
    dialog.querySelectorAll('.spark').forEach(p => p.remove());
  }
  sima.addEventListener('click', () => {
    cleanup();
    if (reduced.matches) {
      sima.animate([{opacity: 0.75}, {opacity: 1}], {duration: 160});
      return;
    }
    const stretch = vertical ? 'scale(.84,1.18)' : 'scale(1.2,.83)';
    vertical = !vertical;
    picture.animate([{transform:'scale(1)'}, {transform:stretch,offset:.34},
      {transform: vertical ? 'scale(.94,1.05)' : 'scale(1.05,.94)',offset:.7},
      {transform:'scale(1)'}], {duration:480, easing:'ease-out'});
    for (let i=0; i<16; i++) {
      const spark = document.createElement('i');
      spark.className = 'spark';
      spark.setAttribute('aria-hidden','true');
      spark.style.background = ['#ffc554','#a98bff','#ff86b3','#73d6fa'][i%4];
      sima.parentElement.append(spark);
      const angle = 2*Math.PI*i/16 + Math.random()*.18;
      const r = 99 + Math.random()*60;
      const x = Math.cos(angle)*r;
      const y = Math.sin(angle)*r;
      const fly = spark.animate([
        {transform:'translate(0,0) scale(.5)', opacity:0},
        {transform:'translate('+x*.7+'px,'+y*.7+'px) rotate(60deg)',opacity:1,offset:.36},
        {transform:'translate('+x+'px,'+(y+22)+'px) rotate(230deg) scale(.35)',opacity:0}
      ], {duration:570+Math.random()*240,easing:'ease-out'});
      fly.onfinish = () => spark.remove();
    }
  });
})();
