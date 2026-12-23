(() => {
  const maxLinks = 3;
  // The server accepts fragment positions up to 48 hours (the longest Twitch
  // recording); the fragment length itself is not limited.
  const maxFragmentPosition = 48 * 60 * 60;
  const form = document.querySelector('#linkForm');
  const allowedHosts = new Set(form.dataset.sourceHosts.split(' '));
  const rowsContainer = document.querySelector('#linkRows');
  const addLinkButton = document.querySelector('#addLinkButton');
  const pasteButton = document.querySelector('#pasteButton');
  const clearButton = document.querySelector('#clearButton');
  const downloadAllButton = document.querySelector('#downloadAllButton');
  const formMessage = document.querySelector('#formMessage');
  const linkCounter = document.querySelector('#linkCounter');
  const fragmentDialog = document.querySelector('#fragmentDialog');
  const fragmentCloseButton = document.querySelector('#fragmentCloseButton');
  const fragmentVideoTitle = document.querySelector('#fragmentVideoTitle');
  const fragmentStartSlider = document.querySelector('#fragmentStartSlider');
  const fragmentEndSlider = document.querySelector('#fragmentEndSlider');
  const fragmentStartValue = document.querySelector('#fragmentStartValue');
  const fragmentEndValue = document.querySelector('#fragmentEndValue');
  const fragmentSelectedDuration = document.querySelector('#fragmentSelectedDuration');
  const fragmentPreviewButton = document.querySelector('#fragmentPreviewButton');
  const fragmentApplyButton = document.querySelector('#fragmentApplyButton');
  const fragmentPreviewPlaceholder = document.querySelector('#fragmentPreviewPlaceholder');
  const fragmentPreviewStatus = document.querySelector('#fragmentPreviewStatus');
  const fragmentVideo = document.querySelector('#fragmentVideo');
  const fragmentAudio = document.querySelector('#fragmentAudio');
  let activeFragmentRow = null;
  let previewAbortController = null;
  let previewObjectURL = '';

  let rows = [];
  let nextRowId = 1;

  function setFormMessage(message, type = 'error') {
    formMessage.textContent = message;
    formMessage.classList.toggle('is-success', type === 'success');
    formMessage.classList.toggle('is-error', type === 'error' && Boolean(message));
  }

  function formatFileSize(value) {
    if (!Number.isFinite(value) || value <= 0) return 'Размер неизвестен';
    const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
    let size = value;
    let unit = 0;
    while (size >= 1024 && unit < units.length - 1) {
      size /= 1024;
      unit += 1;
    }
    return `${size.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
  }

  function normalizeURL(value) {
    const raw = value.trim();
    if (!raw || raw.length > 2048 || /[\r\n\t\\]/.test(raw)) {
      return { url: '', error: 'Вставь корректную ссылку HTTPS.' };
    }

    let parsed;
    try {
      parsed = new URL(raw);
    } catch {
      return { url: '', error: 'Проверь ссылку: похоже, в ней опечатка.' };
    }

    const host = parsed.hostname.toLowerCase().replace(/\.$/, '');
    if (parsed.protocol !== 'https:' || parsed.username || parsed.password || !host) {
      return { url: '', error: 'Используй HTTPS-ссылку без логина и пароля.' };
    }
    if (parsed.port && parsed.port !== '443') {
      return { url: '', error: 'Разрешены только стандартные HTTPS-ссылки.' };
    }
    if (!allowedHosts.has(host)) {
      return { url: '', error: 'Эта платформа пока не поддерживается.' };
    }

    if (host === 'r2be.ru') {
      const match = parsed.pathname.match(/^\/([A-Za-z0-9_-]{3,64})\/?$/);
      if (!match) return { url: '', error: 'Скопируй короткую ссылку на ролик через «Поделиться» на RUTUBE.' };
      return { url: `https://r2be.ru/${match[1]}`, error: '' };
    }

    if (host === 'rutube.ru' || host === 'www.rutube.ru' || host === 'm.rutube.ru') {
      const numeric = parsed.pathname.match(/^\/(video|play)\/embed\/([0-9]{1,20})\/?$/);
      if (numeric) return { url: `https://rutube.ru/${numeric[1]}/embed/${numeric[2]}`, error: '' };
      const match = parsed.pathname.match(/^\/(?:video|shorts|(?:play\/)?embed)\/([a-z0-9]{32})\/?$/);
      if (!match) {
        return { url: '', error: 'Открой публичное видео или Shorts на RUTUBE и скопируй ссылку через «Поделиться».' };
      }
      return { url: `https://rutube.ru/video/${match[1]}/`, error: '' };
    }

    parsed.hash = '';
    return { url: parsed.href, error: '' };
  }

  function safeThumbnailURL(value) {
    if (typeof value !== 'string' || value.length > 2048) return '';
    try {
      const parsed = new URL(value);
      if (parsed.protocol !== 'https:' || parsed.username || parsed.password) return '';
      return parsed.href;
    } catch {
      return '';
    }
  }

  function createElement(tag, className, text) {
    const element = document.createElement(tag);
    if (className) element.className = className;
    if (text !== undefined) element.textContent = text;
    return element;
  }

  function setButtonProgress(button, active, progress = null) {
    if (!button) return;
    button.classList.toggle('is-progressing', active);
    button.setAttribute('aria-busy', String(active));
    if (active && Number.isFinite(progress)) {
      button.classList.add('has-determinate-progress');
      button.style.setProperty('--button-progress', `${Math.max(0, Math.min(progress, 1)) * 100}%`);
    } else {
      button.classList.remove('has-determinate-progress');
      button.style.removeProperty('--button-progress');
    }
  }

  function flashButtonProgress(button, duration = 420) {
    setButtonProgress(button, true);
    window.setTimeout(() => setButtonProgress(button, false), duration);
  }

  async function readResponseBlob(response, progressButton) {
    if (!response.body || typeof response.body.getReader !== 'function') {
      return response.blob();
    }

    const total = Number(response.headers.get('Content-Length'));
    const reader = response.body.getReader();
    const chunks = [];
    let received = 0;
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      received += value.byteLength;
      if (Number.isFinite(total) && total > 0) {
        setButtonProgress(progressButton, true, received / total);
      }
    }
    const contentType = response.headers.get('Content-Type') || 'application/octet-stream';
    return new Blob(chunks, { type: contentType });
  }

  function createRow(value = '') {
    const row = {
      id: nextRowId++,
      value,
      mode: 'video',
      infoStatus: 'idle',
      infoData: null,
      infoError: '',
      requestedURL: '',
      requestSerial: 0,
      abortController: null,
      infoTimer: null,
      section: null,
      element: null
    };

    const root = createElement('section', 'link-row');
    root.dataset.rowId = String(row.id);

    const main = createElement('div', 'link-row-main');
    const number = createElement('span', 'row-number', '[1]');
    const inputWrap = createElement('div', 'row-input-wrap');
    const icon = createElement('img', 'link-icon');
    icon.src = '/platforms/link-icon.webp';
    icon.alt = '';
    icon.width = 22;
    icon.height = 22;
    const input = createElement('input', 'row-url-input');
    input.type = 'url';
    input.inputMode = 'url';
    input.autocomplete = 'url';
    input.spellcheck = false;
    input.maxLength = 2048;
    input.placeholder = 'Вставьте ссылку на видео...';
    input.setAttribute('aria-label', 'Ссылка на видео');
    input.value = value;
    inputWrap.append(icon, input);

    const removeButton = createElement('button', 'row-remove-button', 'Удалить');
    removeButton.type = 'button';
    removeButton.setAttribute('aria-label', 'Удалить ссылку');

    const modeSelect = createElement('select', 'row-mode-select');
    modeSelect.setAttribute('aria-label', 'Формат загрузки');
    const videoOption = createElement('option', '', 'Видео');
    videoOption.value = 'video';
    const audioOption = createElement('option', '', 'MP3');
    audioOption.value = 'audio';
    modeSelect.append(videoOption, audioOption);
    const modes = createElement('div', 'mode-pills');
    modes.setAttribute('role', 'group');
    modes.setAttribute('aria-label', 'Формат загрузки');
    row.modes = modes;

    const fragmentButton = createElement('button', 'row-fragment-button', 'Выбрать фрагмент');
    fragmentButton.type = 'button';
    fragmentButton.hidden = true;

    const downloadButton = createElement('button', 'row-download-button', 'Скачать');
    downloadButton.type = 'button';
    downloadButton.disabled = true;

    const actions = createElement('div', 'row-actions');
    const downloadWrap = createElement('div', 'download-wrap');
    row.retryBadge = createElement('span', 'retry-badge');
    row.retryBadge.setAttribute('aria-hidden', 'true');
    row.retryBadge.hidden = true;
    row.retryBadge.innerHTML = '<svg width="23" height="22" viewBox="0 0 24 22"><path d="M10 2Q12 -1 14 2L23 18Q24 21 21 21H3Q0 21 1 18Z" fill="#ff9e32" stroke="#351c08"/><path d="M12 7v6" stroke="#2b1503" stroke-width="2.4" stroke-linecap="round"/><circle cx="12" cy="17" r="1.4" fill="#2b1503"/></svg>';
    downloadWrap.append(downloadButton, row.retryBadge);
    actions.append(removeButton, modeSelect, modes, fragmentButton, downloadWrap);
    main.append(number, inputWrap, actions);

    const details = createElement('div', 'row-details');
    const status = createElement('p', 'row-status', '');
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');

    const info = createElement('div', 'row-info');
    info.hidden = true;
    const thumbnail = createElement('img', 'row-thumbnail');
    thumbnail.alt = 'Превью видео';
    thumbnail.referrerPolicy = 'no-referrer';
    thumbnail.hidden = true;
    const infoText = createElement('div', 'row-info-text');
    const title = createElement('p', 'row-info-title');
    const meta = createElement('p', 'row-info-meta');
    infoText.append(title, meta);
    info.append(thumbnail, infoText);

    const qualityWrap = createElement('div', 'row-quality-wrap');
    const qualityLabel = createElement('span', '', 'Качество');
    const qualitySelect = createElement('select', 'row-quality-select');
    qualitySelect.setAttribute('aria-label', 'Качество видео');
    const qualityButton = createElement('button', 'quality-trigger');
    qualityButton.type = 'button';
    qualityButton.setAttribute('aria-haspopup', 'dialog');
    qualityButton.setAttribute('aria-label', 'Выбрать качество видео');
    qualityButton.setAttribute('aria-description', 'Откроется список форматов');
    qualityButton.onclick = () => showQuality(row);
    row.qualityButton = qualityButton;
    qualityWrap.append(qualityLabel, qualitySelect, qualityButton);
    qualityWrap.hidden = true;

    const fragmentNote = createElement('div', 'row-fragment-note');
    fragmentNote.hidden = true;
    const fragmentNoteText = createElement('span', 'row-fragment-note-text');
    fragmentNote.append(fragmentNoteText);
    row.gallery = createElement('div', 'tt-gallery');
    row.gallery.hidden = true;
    row.picks = new Set();
    details.append(status, info, row.gallery, qualityWrap, fragmentNote);
    root.append(main, details);

    row.element = root;
    row.number = number;
    row.input = input;
    row.removeButton = removeButton;
    row.modeSelect = modeSelect;
    row.actions = actions;
    row.downloadButton = downloadButton;
    row.fragmentButton = fragmentButton;
    row.fragmentNote = fragmentNote;
    row.fragmentNoteText = fragmentNoteText;

    row.status = status;
    row.info = info;
    row.thumbnail = thumbnail;
    row.title = title;
    row.meta = meta;
    row.qualityWrap = qualityWrap;
    row.qualitySelect = qualitySelect;

    input.addEventListener('input', () => {
      invalidateRowInfo(row);
      row.value = input.value;
      updateInterface();
      if (formMessage.textContent) setFormMessage('');
      if (input.value.trim()) {
        row.infoTimer = window.setTimeout(() => loadInfo(row), 650);
      }
    });

    input.addEventListener('blur', () => {
      if (row.infoTimer) window.clearTimeout(row.infoTimer);
      row.infoTimer = null;
      if (input.value.trim() && row.infoStatus === 'idle') loadInfo(row);
    });

    input.addEventListener('keydown', (event) => {
      if (event.key === 'Enter') {
        event.preventDefault();
        input.blur();
      }
    });

    input.addEventListener('paste', (event) => {
      const pasted = event.clipboardData?.getData('text') || '';
      const values = pasted.split(/\r?\n/).map((item) => item.trim()).filter(Boolean);
      if (values.length > 1) {
        event.preventDefault();
        fillRows(values);
      }
    });

    removeButton.addEventListener('click', () => { flashButtonProgress(removeButton); removeRow(row); });
    fragmentButton.addEventListener('click', () => { flashButtonProgress(fragmentButton); openFragmentDialog(row); });

    modeSelect.addEventListener('change', () => {
      if (activeFragmentRow === row) fragmentDialog.close();
      row.mode = modeSelect.value;
      updateQualityVisibility(row);
      updateInterface();
    });
    downloadButton.addEventListener('click', () => {
      if (row.infoStatus !== 'success') {
        loadInfo(row);
        setFormMessage('Сначала проверяем ссылку. Кнопка скачивания станет доступна после получения информации.', 'success');
        return;
      }
      triggerDownload(row);
    });
    qualitySelect.addEventListener('change', () => {
      row.selectedFormat = qualitySelect.value;
      qualityButton.textContent = qualitySummary(qualitySelect);
    });

    return row;
  }

  function renderFragmentNote(row) {
    const visible = Boolean(row.section) && row.infoStatus === 'success';
    row.fragmentNote.hidden = !visible;
    row.fragmentNoteText.textContent = row.section
      ? `Выбран фрагмент: ${formatTime(row.section.start)} — ${formatTime(row.section.end)}`
      : '';
  }

  const fragmentClearButton = document.querySelector('#fragmentClearButton');
  fragmentClearButton.addEventListener('click', () => {
    if (activeFragmentRow) clearFragment(activeFragmentRow);
  });

  function clearFragment(row) {
    if (!row.section) return;
    if (activeFragmentRow === row) fragmentDialog.close();
    row.section = null;
    renderFragmentNote(row);
    if (row.infoStatus === 'success') {
      row.status.className = 'row-status is-success';
      row.status.textContent = row.mode === 'audio'
        ? 'Фрагмент убран. MP3 скачается целиком.'
        : 'Фрагмент убран. Видео скачается целиком.';
    }
    updateInterface();
    row.fragmentButton.focus();
  }

  function invalidateRowInfo(row) {
    row.requestSerial += 1;
    row.pendingDownload?.abort();
    row.pendingDownload = null;
    row.retryBadge.hidden = true;
    setButtonProgress(row.downloadButton, false);
    if (row.infoTimer) window.clearTimeout(row.infoTimer);
    row.infoTimer = null;
    if (row.abortController) row.abortController.abort();
    row.abortController = null;
    row.requestedURL = '';
    row.gallery.replaceChildren();
    row.gallery.hidden = true;
    row.picks.clear();
    if (row.normalModes) {
      row.modeSelect.replaceChildren(...row.normalModes);
      row.modeSelect.value = row.mode = row.previousMode;
      row.normalModes = null;
    }
    row.infoData = null;
    row.infoError = '';
    row.infoStatus = 'idle';
    row.section = null;
    row.fragmentButton.hidden = true;
    row.fragmentButton.textContent = 'Выбрать фрагмент';
    renderFragmentNote(row);
    if (activeFragmentRow === row) fragmentDialog.close();
    row.info.hidden = true;
    row.thumbnail.hidden = true;
    row.qualityWrap.hidden = true;
    row.qualitySelect.replaceChildren();
    row.status.className = 'row-status';
    row.status.textContent = '';
    row.downloadButton.disabled = true;
  }

  function removeRow(row) {
    row.pendingDownload?.abort();
    if (activeFragmentRow === row) fragmentDialog.close();
    if (row.abortController) row.abortController.abort();
    if (row.infoTimer) window.clearTimeout(row.infoTimer);
    rows = rows.filter((item) => item !== row);
    if (rows.length === 0) rows.push(createRow());
    renderRows();
    updateInterface();
  }

  function renderRows() {
    rowsContainer.replaceChildren(...rows.map((row, index) => {
      row.number.textContent = `[${index + 1}]`;
      row.input.setAttribute('aria-label', `Ссылка ${index + 1}`);
      row.removeButton.setAttribute('aria-label', `Удалить ссылку ${index + 1}`);
      return row.element;
    }));
  }

  function updateQualityVisibility(row) {
    row.qualityWrap.hidden = row.mode !== 'video' || row.infoStatus !== 'success' || row.qualitySelect.options.length <= 1;
  }

  function updateInterface() {
    const filledRows = rows.filter((row) => row.input.value.trim());
    const readyRows = filledRows.filter((row) => row.infoStatus === 'success');
    linkCounter.firstChild.textContent = String(filledRows.length);
    linkCounter.classList.toggle('is-over-limit', rows.length > maxLinks);

    const lastRow = rows[rows.length - 1];
    addLinkButton.hidden = rows.length >= maxLinks || !lastRow?.input.value.trim();
    downloadAllButton.disabled = filledRows.length === 0 || readyRows.length !== filledRows.length || filledRows.some(row => row.pendingDownload || needsChoice(row));
    downloadAllButton.querySelector('span').textContent = readyRows.length > 0
      ? `Скачать всё (${readyRows.length})`
      : 'Скачать всё';

    for (const row of rows) {
      const hasValue = Boolean(row.input.value.trim());
      row.modeSelect.disabled = row.qualitySelect.disabled = row.qualityButton.disabled = row.fragmentButton.disabled = Boolean(row.pendingDownload);
      const options = Array.from(row.modeSelect.options);
      const signature = options.map(o => o.value).join('|');
      if (row.modes.dataset.options !== signature) {
        row.modes.dataset.options = signature;
        row.modes.replaceChildren(...options.map(option => {
          const button = createElement('button', '', option.textContent);
          button.type = 'button';
          button.value = option.value;
          button.onclick = () => {
            row.modeSelect.value = option.value;
            row.modeSelect.dispatchEvent(new Event('change', { bubbles: true }));
          };
          return button;
        }));
      }
      for (const button of row.modes.children) {
        button.disabled = row.modeSelect.disabled || button.value === 'unavailable';
        button.setAttribute('aria-pressed', String(row.mode === button.value));
      }
      row.gallery.hidden = row.mode !== 'photos';
      for (const button of row.gallery.querySelectorAll('button')) button.disabled = Boolean(row.pendingDownload);
      row.downloadButton.disabled = needsChoice(row) || !hasValue || row.infoStatus === 'loading' || Boolean(row.pendingDownload);
      row.fragmentButton.hidden = row.infoStatus !== 'success' || !Number.isFinite(row.infoData?.duration) || row.infoData.duration < 1 || row.infoData.is_live === true;
      row.fragmentButton.textContent = row.section ? 'Изменить фрагмент' : 'Выбрать фрагмент';
      if (row.infoStatus === 'loading') {
        row.downloadButton.textContent = 'Проверяем…';
      } else if (row.infoStatus === 'error') {
        row.downloadButton.textContent = 'Повторить';
      } else {
        row.downloadButton.textContent = row.mode === 'unavailable' ? 'Недоступно' :
          row.mode === 'photos' ? (row.picks.size > 1 ? 'Скачать ZIP' : row.picks.size ? 'Скачать фото' : 'Выбери фото') : row.mode === 'audio' ? 'Скачать MP3' : 'Скачать видео';
      }
    }
  }

  function appendRow(value = '') {
    if (rows.length >= maxLinks) return null;
    const row = createRow(value);
    rows.push(row);
    renderRows();
    updateInterface();
    return row;
  }

  function fillRows(values) {
    const cleaned = values.map((item) => item.trim()).filter(Boolean);
    if (cleaned.length > maxLinks) {
      setFormMessage('Можно добавить не больше трёх ссылок за один раз.');
      return;
    }

    rows.forEach((row) => {
      row.pendingDownload?.abort();
      if (row.abortController) row.abortController.abort();
      if (row.infoTimer) window.clearTimeout(row.infoTimer);
    });
    rows = cleaned.length ? cleaned.map((value) => createRow(value)) : [createRow()];
    renderRows();
    updateInterface();
    setFormMessage(cleaned.length ? `Добавлено ссылок: ${cleaned.length}. Получаем информацию…` : '');
    rows.filter((row) => row.input.value.trim()).forEach((row) => loadInfo(row));
  }

  function compactCodec(value) {
    if (typeof value !== 'string' || !value || value === 'none') return '';
    const codec = value.split('.')[0].toLowerCase();
    const names = {
      avc1: 'H.264', h264: 'H.264', vp09: 'VP9', vp9: 'VP9',
      av01: 'AV1', hev1: 'HEVC', hvc1: 'HEVC', mp4v: 'MPEG-4',
      mp4a: 'AAC', aac: 'AAC', opus: 'Opus', vorbis: 'Vorbis',
      ac3: 'AC-3', ec3: 'E-AC-3', mp3: 'MP3', flac: 'FLAC'
    };
    return names[codec] || codec.toUpperCase();
  }

  function describeFormat(format) {
    const parts = [];
    const resolution = typeof format.resolution === 'string' && format.resolution !== 'audio only'
      ? format.resolution
      : (Number.isFinite(format.width) && Number.isFinite(format.height) && format.width > 0 && format.height > 0
        ? `${Math.round(format.width)}×${Math.round(format.height)}`
        : (Number.isFinite(format.height) && format.height > 0 ? `${Math.round(format.height)}p` : 'Качество неизвестно'));
    parts.push(resolution);

    if (typeof format.ext === 'string' && format.ext) parts.push(format.ext.toUpperCase());
    if (Number.isFinite(format.fps) && format.fps > 0) parts.push(`${Math.round(format.fps)} FPS`);

    const videoCodec = compactCodec(format.vcodec);
    const audioCodec = compactCodec(format.acodec);
    const codecs = [videoCodec, audioCodec].filter(Boolean);
    if (codecs.length) parts.push(codecs.join(' + '));
    if (Number.isFinite(format.tbr) && format.tbr > 0) parts.push(`${Math.round(format.tbr)} кбит/с`);

    const sizeLabel = formatFileSize(format.filesize || format.filesize_approx);
    if (sizeLabel) parts.push(sizeLabel);
    if (typeof format.format_note === 'string' && format.format_note && !parts.includes(format.format_note)) {
      parts.push(format.format_note);
    }
    return parts.join(' · ');
  }

  // Keep the select as the only source of truth for single, fragment and ZIP downloads.
  function qualitySummary(select) {
    const option = select.selectedOptions[0];
    return option?.value ? option.dataset.summary : 'Лучшее доступное';
  }

  function showQuality(row) {
    const select = row.qualitySelect;
    if (select.disabled || row.qualityWrap.hidden) return;
    const sheet = createElement('dialog', 'quality-sheet');
    sheet.setAttribute('aria-labelledby', 'qualityHeading');
    const header = createElement('div', 'quality-heading');
    const title = createElement('h2', '', 'Качество видео');
    title.id = 'qualityHeading';
    const close = createElement('button', 'quality-close', '×');
    close.type = 'button';
    close.setAttribute('aria-label', 'Закрыть');
    close.onclick = () => sheet.close();
    header.append(title, close);
    const list = createElement('div', 'quality-list');
    let active;
    for (const option of select.options) {
      const button = createElement('button', 'quality-choice');
      button.type = 'button';
      button.setAttribute('aria-pressed', String(option.selected));
      if (option.selected) active = button;
      const body = createElement('span', 'quality-text');
      const main = createElement('span', 'quality-name', option.dataset.res || 'Лучшее доступное');
      if (option.value) main.append(createElement('span', 'quality-type', option.dataset.ext.toUpperCase()));
      body.append(main);
      const note = option.dataset.note || (option.value ? '' : 'Автоматический выбор');
      if (note) body.append(createElement('span', 'quality-note', note));
      button.append(body, createElement('span', 'quality-size', option.dataset.size || ''),
        createElement('span', 'quality-mark'));
      button.onclick = () => {
        if (row.qualityWrap.isConnected && !select.disabled && option.parentNode === select) {
          select.value = option.value;
          select.dispatchEvent(new Event('change', { bubbles: true }));
        }
        sheet.close();
      };
      list.append(button);
    }
    list.addEventListener('keydown', event => {
      const current = Array.from(list.children).indexOf(event.target);
      const last = list.children.length - 1;
      const next = { ArrowUp: current - 1, ArrowDown: current + 1, Home: 0, End: last };
      if (!Object.hasOwn(next, event.key)) return;
      event.preventDefault();
      list.children[Math.max(0, Math.min(last, next[event.key]))].focus();
    });
    sheet.append(header, list);
    sheet.addEventListener('click', event => {
      if (event.target !== sheet) return;
      const r = sheet.getBoundingClientRect();
      if (event.clientX < r.left || event.clientX > r.right || event.clientY < r.top || event.clientY > r.bottom) sheet.close();
    });
    sheet.addEventListener('close', () => sheet.remove(), { once: true });
    document.body.append(sheet);
    sheet.showModal();
    active?.focus({ preventScroll: true });
    active?.scrollIntoView({ block: 'nearest' });
  }

  function fillFormats(row, formats) {
    row.qualitySelect.replaceChildren();
    const automatic = createElement('option', '', 'Лучшее доступное качество');
    automatic.value = '';
    automatic.dataset.ext = 'mp4';
    row.qualitySelect.append(automatic);

    if (!Array.isArray(formats)) return;

    const candidates = formats
      .filter((format) => format && typeof format.format_id === 'string')
      .filter((format) => /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(format.format_id))
      .filter((format) => format.vcodec !== 'none')
      .sort((left, right) => {
        const numericKeys = ['height', 'fps', 'tbr', 'filesize'];
        for (const key of numericKeys) {
          const difference = (Number(right[key]) || 0) - (Number(left[key]) || 0);
          if (difference !== 0) return difference;
        }
        return String(left.format_id).localeCompare(String(right.format_id), undefined, { numeric: true });
      });

    const uniqueFormats = [];
    const seenIDs = new Set();
    const labelCounts = new Map();
    // RUTUBE lists the same rendition on multiple delivery hosts.
    const rutube = row.requestedURL?.startsWith('https://rutube.ru/video/') || row.requestedURL?.startsWith('https://r2be.ru/');
    for (const format of candidates) {
      if (seenIDs.has(format.format_id)) continue;
      seenIDs.add(format.format_id);
      const baseLabel = describeFormat(format);
      if (rutube && labelCounts.has(baseLabel)) continue;
      labelCounts.set(baseLabel, (labelCounts.get(baseLabel) || 0) + 1);
      uniqueFormats.push({ format, baseLabel });
    }

    for (const { format, baseLabel } of uniqueFormats) {
      const label = labelCounts.get(baseLabel) > 1
        ? `${baseLabel} · ID ${format.format_id}`
        : baseLabel;
      const option = createElement('option', '', label);
      option.value = format.format_id;
      option.dataset.ext = typeof format.ext === 'string' && /^[a-z0-9]{2,5}$/i.test(format.ext)
        ? format.ext.toLowerCase()
        : 'mp4';
      const res = format.width > 0 && format.height > 0
        ? Math.min(format.width, format.height) + 'p'
        : format.height > 0 ? format.height + 'p' : format.resolution || 'ID ' + option.value;
      const fps = format.fps > 0 ? Math.round(format.fps) + ' FPS' : '';
      const size = format.filesize || format.filesize_approx;
      option.dataset.res = res;
      option.dataset.size = size > 0 ? (format.filesize ? '' : '≈ ') + formatFileSize(size) : '';
      option.dataset.summary = [res, option.dataset.ext.toUpperCase(), compactCodec(format.vcodec), fps].filter(Boolean).join(' · ');
      option.dataset.note = [compactCodec(format.vcodec), fps,
        format.tbr > 0 ? Math.round(format.tbr) + ' кбит/с' : '',
        labelCounts.get(baseLabel) > 1 ? 'ID ' + option.value : ''].filter(Boolean).join(' · ');
      row.qualitySelect.append(option);
    }

    row.selectedFormat = '';
    row.qualitySelect.value = '';
    row.qualityButton.textContent = qualitySummary(row.qualitySelect);
  }

  function needsChoice(row) {
    return row.mode === 'unavailable' || (row.mode === 'photos' && !row.picks.size);
  }

  function showPhotos(row, data) {
    const bar = createElement('div', 'tt-bar');
    const count = createElement('span');
    count.setAttribute('aria-live', 'polite');
    const all = createElement('button');
    all.type = 'button';
    bar.append(count, all);
    const grid = createElement('div', 'tt-grid');
    row.gallery.replaceChildren(bar, grid);
    const total = data.tiktok_photos;
    function refresh() {
      count.textContent = 'Выбрано ' + row.picks.size + ' из ' + total;
      all.textContent = row.picks.size === total ? 'Снять выбор' : 'Выбрать все';
      Array.from(grid.children).forEach((b, i) => b.setAttribute('aria-pressed', String(row.picks.has(i + 1))));
      updateInterface();
    }
    all.onclick = () => {
      if (row.picks.size === total) row.picks.clear();
      else for (let i = 1; i <= total; i++) row.picks.add(i);
      refresh();
    };
    for (let i = 1; i <= total; i++) {
      const tile = createElement('button', 'tt-photo');
      tile.type = 'button';
      tile.setAttribute('aria-label', 'Фото ' + i);
      const url = safeThumbnailURL(data.tiktok_previews?.[i - 1]);
      if (url && /\.tiktokcdn(?:-us|-eu)?\.com$/.test(new URL(url).hostname)) {
        const image = createElement('img');
        image.referrerPolicy = 'no-referrer';
        image.alt = '';
        image.loading = 'lazy';
        image.onerror = () => image.remove();
        image.src = url;
        tile.append(image);
      }
      tile.append(createElement('span', '', String(i)));
      tile.onclick = () => {
        if (row.picks.has(i)) row.picks.delete(i);
        else row.picks.add(i);
        refresh();
      };
      grid.append(tile);
    }
    refresh();
  }

  function setRowInfo(row, data) {
    row.infoData = data;
    row.infoStatus = 'success';
    row.status.className = 'row-status is-success';
    row.status.textContent = 'Информация получена';
    row.downloadButton.textContent = 'Скачать';
    row.downloadButton.disabled = false;
    row.title.textContent = typeof data.title === 'string' && data.title.trim()
      ? data.title.trim()
      : 'Видео без названия';

    if (Number.isInteger(data.tiktok_photos)) {
      row.previousMode = row.mode;
      row.normalModes = Array.from(row.modeSelect.options);
      row.modeSelect.replaceChildren();
      if (data.tiktok_photos > 0) row.modeSelect.add(new Option('Фото', 'photos'));
      else row.modeSelect.add(new Option('Видео', 'unavailable'));
      if (data.tiktok_audio) row.modeSelect.add(new Option('MP3', 'audio'));
      row.modeSelect.value = row.mode === 'audio' && data.tiktok_audio ? 'audio' : row.modeSelect.options[0].value;
      row.mode = row.modeSelect.value;
      if (data.tiktok_photos > 0) showPhotos(row, data);
    }
    fillFormats(row, data.formats);

    const details = [];
    if (Number.isFinite(data.duration) && data.duration > 0) details.push(`Длительность ${formatTime(data.duration)}`);
    if (Number.isFinite(data.fps) && data.fps > 0) details.push(`${Math.round(data.fps)} FPS`);
    if (Number.isFinite(data.file_size) && data.file_size > 0) details.push(formatFileSize(data.file_size));
    const distinctQualityCount = Math.max(0, row.qualitySelect.options.length - 1);
    if (distinctQualityCount > 0) details.push(`Варианты качества · ${distinctQualityCount}`);
    if (data.tiktok_photos > 0) {
      details.push('Одно фото — отдельным файлом, несколько — в ZIP.');
      if (data.tiktok_audio) details.push('Для звука выбери MP3');
    } else if (data.tiktok_audio) {
      details.push('TikTok не предоставил видео. Если нужен только звук, выбери MP3.');
    }
    row.meta.textContent = details.join(' · ') || 'Информация о качестве недоступна';
    row.fragmentButton.hidden = !Number.isFinite(data.duration) || data.duration < 1 || data.is_live === true;
    renderFragmentNote(row);
    row.info.hidden = false;

    const thumbnail = safeThumbnailURL(data.thumbnail);
    if (thumbnail) {
      row.thumbnail.onload = () => { row.thumbnail.hidden = false; };
      row.thumbnail.onerror = () => { row.thumbnail.hidden = true; };
      row.thumbnail.src = thumbnail;
    } else {
      row.thumbnail.hidden = true;
      row.thumbnail.removeAttribute('src');
    }

    updateQualityVisibility(row);
    updateInterface();
  }

  function setRowError(row, message) {
    row.infoStatus = 'error';
    row.infoError = message;
    row.status.className = 'row-status is-error';
    row.status.textContent = message;
    row.downloadButton.textContent = 'Повторить';
    row.downloadButton.disabled = false;
    row.info.hidden = true;
    row.qualityWrap.hidden = true;
    row.fragmentButton.hidden = true;
    renderFragmentNote(row);
    updateInterface();
  }

  function retryDelay(response) {
    const raw = response.headers.get('Retry-After');
    const seconds = Number.parseInt(raw || '1', 10);
    return Number.isFinite(seconds) ? Math.min(Math.max(seconds, 1), 3600) : 1;
  }

  async function requestInfo(url, signal, attempt) {
    const endpoint = new URL('/api/v1/video/info', window.location.origin);
    endpoint.searchParams.set('url', url);
    endpoint.searchParams.set('try', attempt);
    let response;
    try {
      response = await fetch(endpoint, {
        method: 'POST',
        headers: { Accept: 'application/json' },
        cache: 'no-store',
        credentials: 'same-origin',
        redirect: 'error',
        signal
      });
    } catch (error) {
      if (error.name === 'AbortError') throw error;
      throw temporary('Не удалось связаться с сервером. Проверь соединение и попробуй ещё раз.');
    }

    let payload = {};
    try {
      payload = await response.json();
    } catch {
      if (response.status === 429) throw temporary('Сервер занят.', retryDelay(response));
      if (response.status >= 400 && response.status < 500 && response.status !== 408) {
        throw new Error('Сервер отклонил запрос.');
      }
      throw temporary('Не удалось получить ответ от сервера.');
    }

    if (!response.ok) {
      if (response.status === 429) throw temporary('Сервер занят. Попробуй позже.', retryDelay(response));
      if (payload?.code === 'vk_access_denied' && typeof payload.error === 'string') {
        throw new Error(payload.error);
      }
      if (response.status === 400) {
        throw new Error(typeof payload.error === 'string' ? payload.error : 'Эта ссылка не поддерживается. Проверь адрес.');
      }
      if (response.status >= 500 || response.status === 408) {
        throw temporary('Источник временно недоступен.');
      }
      throw new Error(typeof payload.error === 'string' ? payload.error : 'Не удалось проверить ссылку.');
    }

    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
      throw new Error('Сервер вернул неполную информацию о видео.');
    }
    return payload;
  }

  async function loadInfo(row) {
    const parsed = normalizeURL(row.input.value);
    if (!parsed.url) {
      row.infoStatus = 'error';
      row.status.className = 'row-status is-error';
      row.status.textContent = parsed.error;
      row.downloadButton.disabled = true;
      updateInterface();
      return;
    }

    if (row.requestedURL === parsed.url && (row.infoStatus === 'loading' || row.infoStatus === 'success')) return;

    if (row.abortController) row.abortController.abort();
    const controller = new AbortController();
    row.abortController = controller;
    row.requestedURL = parsed.url;
    row.value = parsed.url;
    row.infoStatus = 'loading';
    row.status.className = 'row-status is-loading';
    row.status.textContent = 'Получаем информацию о видео…';
    row.downloadButton.textContent = 'Проверяем…';
    row.downloadButton.disabled = true;
    setButtonProgress(row.downloadButton, true);
    row.info.hidden = true;
    row.requestSerial += 1;
    const serial = row.requestSerial;
    updateInterface();

    try {
      const data = await withRetries([row], controller.signal, n => requestInfo(parsed.url, controller.signal, n));
      if (serial !== row.requestSerial || normalizeURL(row.input.value).url !== parsed.url) return;
      setRowInfo(row, data);
    } catch (error) {
      if (error.name === 'AbortError' || serial !== row.requestSerial) return;
      setRowError(row, error instanceof Error ? error.message : 'Не удалось проверить ссылку.');
    } finally {
      if (serial === row.requestSerial) {
        row.abortController = null;
        setButtonProgress(row.downloadButton, false);
        updateInterface();
      }
    }
  }

  function buildDownloadURL(row) {
    const parsed = normalizeURL(row.input.value);
    if (!parsed.url) return '';
    const endpoint = new URL('/api/v1/video/download', window.location.origin);
    endpoint.searchParams.set('url', parsed.url);
    if (needsChoice(row)) return '';
    if (row.mode === 'photos') endpoint.searchParams.set('pick', [...row.picks].sort((a,b) => a-b).join(','));
    endpoint.searchParams.set('mode', row.mode);
    if (row.mode === 'video' && row.qualitySelect.value) {
      endpoint.searchParams.set('format_id', row.qualitySelect.value);
    }
    if (row.mode === 'video') {
      endpoint.searchParams.set('ext', row.qualitySelect.selectedOptions[0]?.dataset.ext || 'mp4');
    }
    if (row.section) {
      endpoint.searchParams.set('start', String(row.section.start));
      endpoint.searchParams.set('end', String(row.section.end));

    }
    return endpoint.href;
  }

  // The download manager writes directly to disk. A per-click cookie from
  // the API signals the HTTP headers, never completion on the user's disk.
  // Each browser attempt has its own receipt. Missing cookies or a response
  // already in progress are ambiguous, so never start a second file then.
  const retrySeconds = [2, 5];
  const maxAttempts = retrySeconds.length + 1;

  function sleep(ms, signal) {
    return new Promise((resolve, reject) => {
      if (signal.aborted) return reject(new DOMException('Отменено', 'AbortError'));
      const stop = () => {
        clearTimeout(timer);
        reject(new DOMException('Отменено', 'AbortError'));
      };
      const timer = setTimeout(() => {
        signal.removeEventListener('abort', stop);
        resolve();
      }, ms);
      signal.addEventListener('abort', stop, {once:true});
    });
  }

  function temporary(message, wait = 0) {
    return Object.assign(new Error(message), {temporary:true, wait});
  }

  async function withRetries(targets, signal, request, preview = false) {
    const message = (attempt, waiting) => {
      const text = (waiting ? 'Попробуем снова. Попытка ' : 'Повторяем запрос. Попытка ') + (attempt + 1) + '/' + maxAttempts;
      if (preview) {
        fragmentPreviewStatus.textContent = text;
        return;
      }
      for (const row of targets) {
        row.retryBadge.hidden = false;
        row.retryBadge.title = text;
        row.status.className = 'row-status is-retrying';
        row.status.textContent = text;
      }
    };
    try {
      for (let n = 0; ; n++) {
        signal.throwIfAborted();
        if (n) message(n, false);
        try {
          return await request(n);
        } catch (error) {
          if (signal.aborted || !error.temporary) throw error;
          if (n === retrySeconds.length) throw new Error('Попытка ' + maxAttempts + '/' + maxAttempts + '. ' + error.message);
          message(n + 1, true);
          await sleep(1000 * Math.max(retrySeconds[n], error.wait || 0), signal);
        }
      }
    } finally {
      if (!preview && !signal.aborted) targets.forEach(row => row.retryBadge.hidden = true);
    }
  }

  async function browserAttempt(href, attempt, signal, batch, audio) {
    const endpoint = new URL(href);
    endpoint.searchParams.set('delivery', 'stream');
    endpoint.searchParams.set('try', attempt);
    const id = Array.from(crypto.getRandomValues(new Uint8Array(12)),
      byte => byte.toString(16).padStart(2, '0')).join('');
    endpoint.searchParams.set('receipt', id);
    const cookie = 'sl_' + id + '=';
    const deadline = Date.now() + (batch || audio ? 215000 : 130000);
    // A download attribute can create a cancelled file even on HTTP 204.
    // Let Content-Disposition start the native download only on success.
    const frame = document.createElement('iframe');
    frame.hidden = true;
    frame.title = 'Подготовка файла';
    frame.src = endpoint.href;
    document.body.append(frame);
    let started = false;
    try {
      do {
        await sleep(400, signal);
        let receipt;
        try { receipt = document.cookie.split(/; */).find(item => item.startsWith(cookie)); }
        catch { break; }
        if (!receipt) continue;
        const [code, wait] = receipt.slice(cookie.length).split('.').map(Number);
        document.cookie = cookie + '; Max-Age=0; Path=/; SameSite=Strict';
        if (code === 200) { started = true; return; }
        if (code === 403) throw new Error('Источник отказал в доступе. Проверь, открывается ли ролик без входа.');
        if (code === 422) throw new Error('Источник не вернул звуковую дорожку. Попробуй скачать видео.');
        if (code === 429) throw temporary('Сервер занят или достигнут лимит запросов.', Math.min(wait || 1, 3600));
        if (code >= 500 || code === 408) throw temporary('Не удалось начать передачу. Попробуй выбрать другое качество.');
        throw new Error('Проверь ссылку, выбранное качество и границы фрагмента.');
      } while (navigator.cookieEnabled && Date.now() < deadline);
      throw new Error('Нет подтверждения от сервера. Проверь загрузки браузера перед повторной попыткой.');
    } finally {
      // Headers can arrive before Chromium hands the stream to the download manager.
      if (started) setTimeout(() => frame.remove(), 15000);
      else frame.remove();
    }
  }

  async function startBrowserDownload(href, targets, batch = false) {
    if (targets.some(row => row.pendingDownload)) return;
    const controller = new AbortController();
    const label = batch ? 'архив' : targets[0].mode === 'photos' ? (targets[0].picks.size === 1 ? 'фото' : 'архив') : targets[0].section ? 'фрагмент' : targets[0].mode === 'audio' ? 'MP3' : 'видео';
    for (const row of targets) {
      row.pendingDownload = controller;
      setButtonProgress(row.downloadButton, true);
      row.status.className = 'row-status is-loading';
      row.status.textContent = 'Готовим ' + label + '… Ждём начала передачи.';
    }
    if (batch) setButtonProgress(downloadAllButton, true);
    updateInterface();
    let ok = false;
    let message;
    try {
      await withRetries(targets, controller.signal, n => browserAttempt(href, n, controller.signal, batch, targets[0].mode === 'audio'));
      ok = true;
      message = 'Сервер начал передавать ' + label + '. Проверь ход скачивания в загрузках браузера.';
    } catch (error) {
      message = controller.signal.aborted ? 'Повторные попытки отменены.' : error.message;
    } finally {
      for (const row of targets) {
        if (row.pendingDownload !== controller) continue;
        row.pendingDownload = null;
        row.retryBadge.hidden = true;
        setButtonProgress(row.downloadButton, false);
        row.status.className = 'row-status ' + (ok ? 'is-success' : 'is-error');
        row.status.textContent = message;
      }
      if (batch) setButtonProgress(downloadAllButton, false);
      updateInterface();
    }
  }

  function triggerDownload(row) {
    if (!row || row.infoStatus !== 'success') return;
    const href = buildDownloadURL(row);
    if (!href) return setFormMessage('Проверь ссылку перед скачиванием.');
    startBrowserDownload(href, [row]);
  }

  function encodeBase64URL(value) {
    const bytes = new TextEncoder().encode(value);
    let binary = '';
    for (let offset = 0; offset < bytes.length; offset += 0x8000) {
      binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
    }
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }

  function buildBatchDownloadURL(readyRows) {
    const items = readyRows.map((row) => ({
      url: normalizeURL(row.input.value).url,
      mode: row.mode,
      format_id: row.mode === 'video' ? row.qualitySelect.value : '',
      ext: row.mode === 'video'
        ? (row.qualitySelect.selectedOptions[0]?.dataset.ext || 'mp4')
        : 'mp3',
      ...(row.section ? { start: row.section.start, end: row.section.end } : {})
    }));
    const endpoint = new URL('/api/v1/video/download-all', window.location.origin);
    endpoint.searchParams.set('items', encodeBase64URL(JSON.stringify({ items })));
    return endpoint.href;
  }

  function submitLinks(event) {
    event.preventDefault();
    const filledRows = rows.filter((row) => row.input.value.trim());
    if (filledRows.length === 0) {
      setFormMessage('Добавь хотя бы одну ссылку.');
      rows[0]?.input.focus();
      return;
    }

    const notReady = filledRows.filter((row) => row.infoStatus !== 'success');
    if (notReady.length > 0) {
      notReady.filter((row) => row.infoStatus === 'idle' || row.infoStatus === 'error')
        .forEach((row) => loadInfo(row));
      setFormMessage('Сначала дождись проверки всех ссылок. Когда карточки будут готовы, нажми «Скачать всё».', 'success');
      return;
    }

    if (filledRows.some(needsChoice)) return setFormMessage('Выбери доступный формат или отметь фотографии.');
    if (filledRows.some(row => row.mode === 'photos')) {
      if (filledRows.length === 1) return triggerDownload(filledRows[0]);
      return setFormMessage('Фото TikTok скачиваются отдельным ZIP. Нажми «Скачать фото» в строке публикации.');
    }
    setFormMessage('');
    startBrowserDownload(buildBatchDownloadURL(filledRows), filledRows, true);
  }

  function formatTime(seconds) {
    if (!Number.isFinite(seconds) || seconds < 0) return '00:00';
    const total = Math.floor(seconds);
    const hours = Math.floor(total / 3600);
    const minutes = Math.floor((total % 3600) / 60);
    const remainder = total % 60;
    return hours > 0
      ? `${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}:${String(remainder).padStart(2, '0')}`
      : `${String(minutes).padStart(2, '0')}:${String(remainder).padStart(2, '0')}`;
  }

  function parseTimeInput(value) {
    const raw = value.trim();
    if (!raw) return null;

    // Accept plain seconds, MM:SS, or HH:MM:SS. Components after the
    // first must be within 0..59 so values like 01:75 are rejected.
    if (/^\d+$/.test(raw)) {
      const seconds = Number(raw);
      return Number.isSafeInteger(seconds) ? seconds : null;
    }

    const parts = raw.split(':');
    if (parts.length !== 2 && parts.length !== 3) return null;
    if (parts.some((part) => !/^\d{1,2}$/.test(part))) return null;

    const numbers = parts.map(Number);
    const seconds = numbers[numbers.length - 1];
    const minutes = numbers[numbers.length - 2];
    if (seconds > 59 || (parts.length === 3 && minutes > 59)) return null;

    if (parts.length === 2) return numbers[0] * 60 + seconds;
    return numbers[0] * 3600 + minutes * 60 + seconds;
  }

  function applyManualFragmentTime(which) {
    const input = which === 'start' ? fragmentStartValue : fragmentEndValue;
    const slider = which === 'start' ? fragmentStartSlider : fragmentEndSlider;
    const parsed = parseTimeInput(input.value);
    const maximum = Number(slider.max);
    if (parsed === null || parsed > maximum) {
      input.setAttribute('aria-invalid', 'true');
      fragmentPreviewStatus.textContent = 'Введи время как ММ:СС или ЧЧ:ММ:СС в пределах длительности видео.';
      input.value = formatTime(Number(slider.value));
      return;
    }

    slider.value = String(parsed);
    refreshFragmentRange(which);
  }

  function clearFragmentPreview() {
    if (previewAbortController) previewAbortController.abort();
    previewAbortController = null;
    if (previewObjectURL) URL.revokeObjectURL(previewObjectURL);
    previewObjectURL = '';
    for (const media of [fragmentVideo, fragmentAudio]) {
      media.pause();
      media.removeAttribute('src');
      media.load();
      media.hidden = true;
    }
    fragmentPreviewPlaceholder.hidden = false;
    fragmentPreviewStatus.textContent = '';
    fragmentPreviewButton.disabled = false;
    fragmentPreviewButton.textContent = 'Предпросмотр';
  }

  function selectedFragmentRange() {
    const start = Number(fragmentStartSlider.value);
    const end = Number(fragmentEndSlider.value);
    if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start || end - start < 1) {
      return null;
    }
    return { start, end };
  }

  function refreshFragmentRange(changed) {
    let start = Number(fragmentStartSlider.value);
    let end = Number(fragmentEndSlider.value);
    if (end <= start) {
      if (changed === 'start') end = start + 1;
      else start = Math.max(0, end - 1);
    }
    fragmentStartSlider.value = String(start);
    fragmentEndSlider.value = String(end);
    fragmentEndValue.value = formatTime(end);
    fragmentStartValue.value = formatTime(start);
    fragmentStartValue.setAttribute('aria-invalid', 'false');
    fragmentEndValue.setAttribute('aria-invalid', 'false');
    fragmentSelectedDuration.textContent = formatTime(end - start);
    clearFragmentPreview();
  }

  function openFragmentDialog(row) {
    if (!row || row.infoStatus !== 'success' || row.infoData?.is_live === true) return;
    const duration = Number(row.infoData?.duration);
    if (!Number.isFinite(duration) || duration < 2) {
      setFormMessage('Для этого видео не удалось определить длительность. Выбор фрагмента недоступен.');
      return;
    }
    activeFragmentRow = row;
    const maximum = Math.max(1, Math.min(Math.floor(duration), maxFragmentPosition));
    fragmentStartSlider.min = '0';
    fragmentStartSlider.max = String(Math.max(0, maximum - 1));
    fragmentEndSlider.min = '1';
    fragmentEndSlider.max = String(maximum);
    const saved = row.section;
    fragmentClearButton.disabled = !saved;
    const start = Math.min(saved?.start ?? 0, maximum - 1);
    const end = Math.max(start + 1, Math.min(saved?.end ?? Math.min(maximum, 60), maximum));
    fragmentStartSlider.value = String(Math.floor(start));
    fragmentEndSlider.value = String(Math.floor(end));
    fragmentVideoTitle.textContent = row.infoData.title || 'Видео';
    fragmentPreviewPlaceholder.hidden = false;
    fragmentPreviewPlaceholder.textContent = row.mode === 'audio'
      ? 'Выбери отрывок и прослушай его перед загрузкой.'
      : 'Выбери отрывок и посмотри его перед загрузкой.';
    refreshFragmentRange('initial');
    fragmentDialog.showModal();
  }

  async function previewSelectedFragment() {
    if (!activeFragmentRow) return;
    const range = selectedFragmentRange();
    if (!range) {
      fragmentPreviewStatus.textContent = 'Выбери корректный временной диапазон.';
      return;
    }
    clearFragmentPreview();
    const row = activeFragmentRow;
    const parsed = normalizeURL(row.input.value);
    if (!parsed.url) {
      fragmentPreviewStatus.textContent = 'Проверь ссылку на видео.';
      return;
    }
    const controller = new AbortController();
    previewAbortController = controller;
    const endpoint = new URL('/api/v1/video/preview', window.location.origin);
    endpoint.searchParams.set('url', parsed.url);
    endpoint.searchParams.set('start', String(range.start));
    endpoint.searchParams.set('end', String(range.end));
    endpoint.searchParams.set('mode', row.mode);
    fragmentPreviewButton.disabled = true;
    setButtonProgress(fragmentPreviewButton, true);
    fragmentPreviewButton.textContent = 'Готовим…';
    fragmentPreviewStatus.textContent = 'Подготавливаем короткий предпросмотр…';

    try {
      const blob = await withRetries([row], controller.signal, async n => {
        endpoint.searchParams.set('try', n);
        try {
          const response = await fetch(endpoint, {
            method: 'GET', cache: 'no-store', credentials: 'same-origin', redirect: 'error',
            signal: controller.signal
          });
          if (response.ok) return await readResponseBlob(response, fragmentPreviewButton);
          const payload = await response.json().catch(() => ({}));
          const msg = payload.error || 'Предпросмотр недоступен.';
          if (response.status === 408 || response.status === 429 || response.status >= 500) throw temporary(msg, retryDelay(response));
          throw new Error(msg);
        } catch (error) {
          if (error instanceof TypeError) throw temporary('Потеряно соединение с сервером.');
          throw error;
        }
      }, true);
      if (!blob.size || blob.size > 24 * 1024 * 1024) {
        throw new Error('Предпросмотр получился слишком большим или пустым. Попробуй другой фрагмент.');
      }
      if (controller.signal.aborted || activeFragmentRow !== row) return;
      previewObjectURL = URL.createObjectURL(blob);
      const media = row.mode === 'audio' ? fragmentAudio : fragmentVideo;
      media.src = previewObjectURL;
      media.hidden = false;
      fragmentPreviewPlaceholder.hidden = true;
      media.load();
      fragmentPreviewStatus.textContent = 'Предпросмотр готов. В нём первые 30 секунд выбранного фрагмента.';
      try {
        await media.play();
      } catch {
        fragmentPreviewStatus.textContent = 'Предпросмотр готов. Нажми воспроизведение.';
      }
    } catch (error) {
      if (error.name !== 'AbortError') {
        fragmentPreviewStatus.textContent = error instanceof Error
          ? error.message
          : 'Не удалось подготовить предпросмотр.';
      }
    } finally {
      if (previewAbortController === controller) previewAbortController = null;
      setButtonProgress(fragmentPreviewButton, false);
      fragmentPreviewButton.disabled = false;
      fragmentPreviewButton.textContent = 'Предпросмотр';
    }
  }

  fragmentStartSlider.addEventListener('input', () => refreshFragmentRange('start'));
  fragmentEndSlider.addEventListener('input', () => refreshFragmentRange('end'));
  fragmentStartValue.addEventListener('change', () => applyManualFragmentTime('start'));
  fragmentEndValue.addEventListener('change', () => applyManualFragmentTime('end'));
  fragmentStartValue.addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); applyManualFragmentTime('start'); } });
  fragmentEndValue.addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); applyManualFragmentTime('end'); } });
  fragmentPreviewButton.addEventListener('click', previewSelectedFragment);
  fragmentApplyButton.addEventListener('click', () => {
    flashButtonProgress(fragmentApplyButton);
    if (!activeFragmentRow) return;
    const range = selectedFragmentRange();
    if (!range) {
      fragmentPreviewStatus.textContent = 'Выбери корректный временной диапазон.';
      return;
    }
    activeFragmentRow.section = range;
    renderFragmentNote(activeFragmentRow);
    activeFragmentRow.fragmentButton.textContent = 'Изменить фрагмент';
    activeFragmentRow.status.className = 'row-status is-success';
    activeFragmentRow.status.textContent = 'Фрагмент выбран. Можно скачивать.';
    updateInterface();
    fragmentDialog.close();
  });
  fragmentCloseButton.addEventListener('click', () => { flashButtonProgress(fragmentCloseButton); fragmentDialog.close(); });
  fragmentDialog.addEventListener('close', () => {
    clearFragmentPreview();
    activeFragmentRow = null;
  });

  form.addEventListener('submit', submitLinks);

  addLinkButton.addEventListener('click', () => {
    flashButtonProgress(addLinkButton);
    const row = appendRow();
    row?.input.focus();
    setFormMessage('');
  });

  pasteButton.addEventListener('click', async () => {
    setButtonProgress(pasteButton, true);
    if (!navigator.clipboard || typeof navigator.clipboard.readText !== 'function') {
      setFormMessage('Браузер не разрешил доступ к буферу. Вставь ссылки вручную.');
      rows[0]?.input.focus();
      setButtonProgress(pasteButton, false);
      return;
    }
    try {
      const value = await navigator.clipboard.readText();
      const links = value.split(/\r?\n/).map((item) => item.trim()).filter(Boolean);
      if (!links.length) {
        setFormMessage('Буфер обмена пуст. Скопируй ссылку и попробуй снова.');
        return;
      }
      fillRows(links);
    } catch {
      setFormMessage('Не получилось прочитать буфер обмена. Вставь ссылки вручную.');
    } finally {
      setButtonProgress(pasteButton, false);
    }
  });

  clearButton.addEventListener('click', () => {
    flashButtonProgress(clearButton);
    rows.forEach((row) => {
      row.pendingDownload?.abort();
      row.abortController?.abort();
      if (row.infoTimer) window.clearTimeout(row.infoTimer);
    });
    rows = [createRow()];
    renderRows();
    updateInterface();
    setFormMessage('');
    rows[0].input.focus();
  });

  rows = [createRow()];
  renderRows();
  updateInterface();
})();
