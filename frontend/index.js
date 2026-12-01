// --- Constants ---
const API_BASE_URL = "/api";
const MAX_MODIFIER_MESSAGE_BYTES = 2 * 1024 * 1024;

// --- State Management ---
const appState = {
    gameState: null,
    lastRollEventId: null,
};

let characterEditor = null;
let modifierWasActive = false;
let modifierSavePending = null;
let modifierSaveTimer = null;

// --- Smooth Scroll State ---
const scrollState = {
    animationId: null,
    isUserScrolling: false,
    lastScrollTop: 0,
    scrollTimeout: null,
    isFirstRender: true,
};

// --- DOM Elements ---
const DOMElements = {
    loginView: document.getElementById('login-view'),
    gameView: document.getElementById('game-view'),
    loginError: document.getElementById('login-error'),
    loginKeyInput: document.getElementById('login-key-input'),
    loginButton: document.getElementById('login-button'),
    createAccountButton: document.getElementById('create-account-button'),
    recoveryKeyPanel: document.getElementById('recovery-key-panel'),
    recoveryKey: document.getElementById('recovery-key'),
    copyRecoveryKeyButton: document.getElementById('copy-recovery-key-button'),
    enterGameButton: document.getElementById('enter-game-button'),
    logoutButton: document.getElementById('logout-button'),
    fullscreenButton: document.getElementById('fullscreen-button'),
    narrativeWindow: document.getElementById('narrative-window'),
    characterStatus: document.getElementById('character-status'),
    opportunitiesSpan: document.getElementById('opportunities'),
    actionInput: document.getElementById('action-input'),
    actionButton: document.getElementById('action-button'),
    startTrialButton: document.getElementById('start-trial-button'),
    loadingSpinner: document.getElementById('loading-spinner'),
    rollOverlay: document.getElementById('roll-overlay'),
    rollPanel: document.getElementById('roll-panel'),
    rollType: document.getElementById('roll-type'),
    rollTarget: document.getElementById('roll-target'),
    rollResultDisplay: document.getElementById('roll-result-display'),
    rollOutcome: document.getElementById('roll-outcome'),
    rollValue: document.getElementById('roll-value'),
    // 浮生手册与测试工具
    guideToggleButton: document.getElementById('guide-toggle-button'),
    guideHeaderButton: document.getElementById('guide-header-button'),
    modifierModeBadge: document.getElementById('modifier-mode-badge'),
    modifierPanel: document.getElementById('modifier-panel'),
    modifierClose: document.getElementById('modifier-close'),
    guidePhase: document.getElementById('guide-phase'),
    guideOpportunities: document.getElementById('guide-opportunities'),
    guideCharacter: document.getElementById('guide-character'),
    guideSpiritStones: document.getElementById('guide-spirit-stones'),
    guideStatusHint: document.getElementById('guide-status-hint'),
    guideNextTitle: document.getElementById('guide-next-title'),
    guideNextCopy: document.getElementById('guide-next-copy'),
    guideStartButton: document.getElementById('guide-start-button'),
    modifierTools: document.getElementById('modifier-tools'),
    modifierApply: document.getElementById('modifier-apply'),
    modOpportunities: document.getElementById('mod-opportunities'),
    modInTrial: document.getElementById('mod-in-trial'),
    modDailySuccess: document.getElementById('mod-daily-success'),
    modPunishment: document.getElementById('mod-punishment'),
    modProcessing: document.getElementById('mod-processing'),
    modifierEntry: document.getElementById('modifier-entry'),
    characterEditor: document.getElementById('character-editor'),
    characterCreate: document.getElementById('character-create'),
    characterClear: document.getElementById('character-clear'),
    characterRestoreHealth: document.getElementById('character-restore-health'),
    modifierFeedback: document.getElementById('modifier-feedback'),
};

// --- API Client ---
const api = {
    async register() {
        const response = await fetch(`${API_BASE_URL}/register`, {
            method: 'POST',
            credentials: 'include',
        });
        if (response.status === 409) {
            throw new Error('此浏览器已经有登录身份。请先登出后再创建新身份。');
        }
        if (!response.ok) {
            const err = await response.json();
            throw new Error(err.detail || '创建身份失败');
        }
        return response.json();
    },
    async login(key) {
        const response = await fetch(`${API_BASE_URL}/login`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ key }),
            credentials: 'include',
        });
        if (!response.ok) {
            const err = await response.json();
            throw new Error(err.detail || '登录失败');
        }
        return response.json();
    },
    async initGame() {
        const response = await fetch(`${API_BASE_URL}/game/init`, {
            method: 'POST',
            credentials: 'include',
        });
        if (response.status === 401) {
            throw new Error('Unauthorized');
        }
        if (!response.ok) throw new Error('Failed to initialize game session');
        return response.json();
    },
    async logout() {
        socketManager.disconnect();
        await fetch(`${API_BASE_URL}/logout`, { method: 'POST', credentials: 'include' });
        window.location.href = '/';
    }
};

// --- WebSocket Manager ---
const socketManager = {
    socket: null,
    reconnectTimer: null,
    stopped: false,
    connect() {
        this.stopped = false;
        clearTimeout(this.reconnectTimer);
        return new Promise((resolve, reject) => {
            if (this.socket && this.socket.readyState === WebSocket.OPEN) {
                resolve();
                return;
            }
            const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
            const host = window.location.host;
            const wsUrl = `${protocol}//${host}${API_BASE_URL}/ws`;
            this.socket = new WebSocket(wsUrl);
            this.socket.binaryType = 'arraybuffer';

            this.socket.onopen = () => {
                console.log("WebSocket established.");
                showLoading(false);
                if (appState.gameState) render();
                resolve();
            };
            this.socket.onmessage = (event) => {
                let message;
                if (event.data instanceof ArrayBuffer) {
                    try {
                        const decompressed = pako.ungzip(new Uint8Array(event.data), { to: 'string' });
                        message = JSON.parse(decompressed);
                    } catch (err) {
                        console.error('Failed to decompress or parse message:', err);
                        return;
                    }
                } else {
                    message = JSON.parse(event.data);
                }
                
                switch (message.type) {
                    case 'full_state':
                        appState.gameState = message.data;
                        checkAndShowRollEvent();
                        render();
                        verifyModifierSave();
                        break;
                    case 'patch':
                        if (appState.gameState && message.patch) {
                            try {
                                const result = jsonpatch.applyPatch(appState.gameState, message.patch, true, false);
                                appState.gameState = result.newDocument;
                                checkAndShowRollEvent();
                                render();
                            } catch (err) {
                                console.error('Failed to apply patch:', err);
                            }
                        }
                        break;
                    case 'error':
                        if (modifierSavePending) finishModifierSave(false, message.detail);
                        else alert(message.detail || '操作未完成，请重试。');
                        break;
                }
            };
            this.socket.onclose = (event) => {
                if (modifierSavePending) finishModifierSave(false, event.code === 1009
                    ? '资料过大，连接已关闭；请减少角色资料后重试。'
                    : '连接已中断，尚未确认保存。重新连接后请核对修改。');
                if (this.stopped) return;
                console.log("Reconnecting...");
                showLoading(true);
                this.reconnectTimer = setTimeout(() => this.connect().catch(() => {}), 5000);
            };
            this.socket.onerror = (error) => { console.error("WebSocket error:", error); DOMElements.loginError.textContent = '无法连接。'; reject(error); };
        });
    },
    disconnect() {
        this.stopped = true;
        clearTimeout(this.reconnectTimer);
        if (this.socket) this.socket.close(1000, 'logout');
        this.socket = null;
    },
    sendAction(action) {
        if (this.socket && this.socket.readyState === WebSocket.OPEN) {
            this.socket.send(JSON.stringify({ action }));
        } else {
            alert("连接已断开，请刷新。");
        }
    },
    sendModifierUpdate(stateData) {
        if (this.socket && this.socket.readyState === WebSocket.OPEN) {
            this.socket.send(JSON.stringify({ action: "__modifier_update__", state_data: stateData }));
            return true;
        }
        return false;
    }
};

// --- UI & Rendering ---
function showView(viewId) {
    document.querySelectorAll('.view').forEach(v => v.classList.remove('active'));
    document.getElementById(viewId).classList.add('active');
}

function renderMarkdownSafe(markdownText) {
    const rawHtml = marked.parse(markdownText || "", { mangle: false, headerIds: false });
    return DOMPurify.sanitize(rawHtml, {
        USE_PROFILES: { html: true },
        FORBID_TAGS: ["script", "style", "iframe", "object", "embed", "link", "meta"],
        FORBID_ATTR: ["onerror", "onload", "onclick", "onmouseover", "onfocus", "onmouseenter", "onmouseleave", "style"],
    });
}

// --- Smooth Scroll Functions ---
function stopSmoothScroll() {
    if (scrollState.animationId) {
        cancelAnimationFrame(scrollState.animationId);
        scrollState.animationId = null;
    }
}

function smoothScrollToBottom(element, pixelsPerSecond = 150) {
    stopSmoothScroll();
    if (scrollState.isUserScrolling) return;
    
    const startScrollTop = element.scrollTop;
    const minScrollDistance = 50;
    
    function tryStartScroll(retryCount = 0) {
        const targetScrollTop = element.scrollHeight - element.clientHeight;
        const distance = targetScrollTop - startScrollTop;
        
        if (distance < minScrollDistance && retryCount < 10) {
            setTimeout(() => tryStartScroll(retryCount + 1), 100);
            return;
        }
        if (distance <= 0) return;
        if (scrollState.isUserScrolling) return;
        
        const startTime = performance.now();
        const duration = (distance / pixelsPerSecond) * 1000;
        
        function animateScroll(currentTime) {
            if (scrollState.isUserScrolling) {
                scrollState.animationId = null;
                return;
            }
            const elapsed = currentTime - startTime;
            const progress = Math.min(elapsed / duration, 1);
            const easeProgress = 1 - (1 - progress) * (1 - progress);
            element.scrollTop = startScrollTop + (distance * easeProgress);
            if (progress < 1) {
                scrollState.animationId = requestAnimationFrame(animateScroll);
            } else {
                scrollState.animationId = null;
            }
        }
        scrollState.animationId = requestAnimationFrame(animateScroll);
    }
    tryStartScroll();
}

function setupScrollInterruptListener(element) {
    element.addEventListener('wheel', () => {
        scrollState.isUserScrolling = true;
        stopSmoothScroll();
        if (scrollState.scrollTimeout) clearTimeout(scrollState.scrollTimeout);
        scrollState.scrollTimeout = setTimeout(() => { scrollState.isUserScrolling = false; }, 2000);
    }, { passive: true });
    
    element.addEventListener('touchstart', () => {
        scrollState.isUserScrolling = true;
        stopSmoothScroll();
    }, { passive: true });
    
    element.addEventListener('touchend', () => {
        if (scrollState.scrollTimeout) clearTimeout(scrollState.scrollTimeout);
        scrollState.scrollTimeout = setTimeout(() => { scrollState.isUserScrolling = false; }, 2000);
    }, { passive: true });
}

function showLoading(isLoading) {
    const showFullscreenSpinner = isLoading && !appState.gameState;
    DOMElements.loadingSpinner.style.display = showFullscreenSpinner ? 'flex' : 'none';
    
    const isProcessing = appState.gameState ? appState.gameState.is_processing : false;
    const buttonsDisabled = isLoading || isProcessing;
    DOMElements.actionInput.disabled = buttonsDisabled;
    DOMElements.actionButton.disabled = buttonsDisabled;
    DOMElements.startTrialButton.disabled = buttonsDisabled;
    
    if (buttonsDisabled && appState.gameState) {
        DOMElements.actionButton.textContent = '推演中…';
    } else {
        DOMElements.actionButton.textContent = '发送';
    }
}

function render() {
    if (!appState.gameState) { showLoading(true); return; }
    showLoading(appState.gameState.is_processing);
    DOMElements.opportunitiesSpan.textContent = appState.gameState.opportunities_remaining;
    renderCharacterStatus();

    const historyContainer = document.createDocumentFragment();
    (appState.gameState.display_history || []).forEach(text => {
        const p = document.createElement('div');
        p.innerHTML = renderMarkdownSafe(text);
        if (text.startsWith('> ')) p.classList.add('user-input-message');
        else if (text.startsWith('【')) p.classList.add('system-message');
        historyContainer.appendChild(p);
    });
    DOMElements.narrativeWindow.innerHTML = '';
    DOMElements.narrativeWindow.appendChild(historyContainer);
    
    if (scrollState.isFirstRender) {
        DOMElements.narrativeWindow.scrollTop = DOMElements.narrativeWindow.scrollHeight;
        scrollState.isFirstRender = false;
    } else {
        smoothScrollToBottom(DOMElements.narrativeWindow, 150);
    }
    
    const { is_in_trial, daily_success_achieved, opportunities_remaining } = appState.gameState;
    const modifier_mode = appState.gameState.username === 'god' && appState.gameState.modifier_allowed === true && appState.gameState.modifier_mode === true;
    const isGod = appState.gameState.username === 'god' && appState.gameState.modifier_allowed === true;
    DOMElements.actionInput.parentElement.classList.toggle('hidden', !(is_in_trial || daily_success_achieved || opportunities_remaining < 0));
    const startButton = DOMElements.startTrialButton;
    startButton.classList.toggle('hidden', is_in_trial || daily_success_achieved || opportunities_remaining < 0);

    if (daily_success_achieved) {
        startButton.textContent = "今日功德圆满";
        startButton.disabled = true;
    } else if (opportunities_remaining <= 0) {
        startButton.textContent = "机缘已尽";
        startButton.disabled = true;
    } else {
        startButton.textContent = opportunities_remaining === 10 ? "开始第一次试炼" : "开启下一次试炼";
        startButton.disabled = appState.gameState.is_processing;
    }

    // The entire panel is gated by the authenticated god account AND command activation.
    DOMElements.modifierEntry.classList.toggle('hidden', !modifier_mode);
    DOMElements.guideHeaderButton.classList.toggle('hidden', !modifier_mode);
    DOMElements.modifierModeBadge.classList.toggle('hidden', !modifier_mode);
    DOMElements.modifierTools.classList.toggle('hidden', !modifier_mode);
    DOMElements.actionInput.parentElement.classList.toggle('hidden', !(is_in_trial || daily_success_achieved || opportunities_remaining < 0) && !isGod);
    if (isGod) {
        DOMElements.actionInput.disabled = appState.gameState.is_processing;
        DOMElements.actionButton.disabled = appState.gameState.is_processing;
    }

    renderGuideState();

    DOMElements.guideStartButton.classList.toggle('hidden', is_in_trial || daily_success_achieved || opportunities_remaining <= 0);
    DOMElements.guideStartButton.disabled = !!appState.gameState.is_processing;
    DOMElements.guideStartButton.textContent = opportunities_remaining === 10 ? '开始第一场梦 →' : '开启下一场梦 →';
    DOMElements.guideNextTitle.textContent = daily_success_achieved
        ? '今日旅程已圆满'
        : opportunities_remaining <= 0
            ? '今日机缘已用尽'
            : is_in_trial
                ? '这一世仍在继续'
                : opportunities_remaining === 10
                    ? '准备好时，开启第一场梦'
                    : '可以开启下一场梦';
    DOMElements.guideNextCopy.textContent = daily_success_achieved
        ? '本日试炼已结束，梦境进度会保留。'
        : opportunities_remaining <= 0
            ? '剩余机缘为零，暂时无法开启新的一世。'
            : is_in_trial
                ? '在故事输入框描述你想做的事；关键行动会自动判定。'
                : '开启新一世会消耗一道机缘；进入之后，你就可以自由描述行动。';
    document.getElementById('guide-quick-actions-section').classList.toggle('hidden', !is_in_trial);
    if (modifier_mode && !modifierWasActive) openModifierPanel();
    if (!modifier_mode && !DOMElements.modifierPanel.classList.contains('hidden')) closeModifierPanel();
    modifierWasActive = modifier_mode;
}

function renderGuideState() {
    const state = appState.gameState;
    if (!state) return;
    const life = state.current_life && typeof state.current_life === 'object' ? state.current_life : null;
    const opportunities = Number.isFinite(Number(state.opportunities_remaining)) ? Number(state.opportunities_remaining) : 0;
    const phase = state.is_processing
        ? '天道推演中'
        : state.daily_success_achieved
            ? '今日已圆满'
            : state.is_in_trial
                ? '轮回进行中'
                : opportunities <= 0
                    ? '机缘已用尽'
                    : '静候新梦';
    const hint = state.is_processing
        ? '天道正在推演你的行动，请稍候片刻。'
        : state.daily_success_achieved
            ? '本日试炼已结束；登出或关闭页面都不会删除存档。'
            : state.is_in_trial
                ? '这一世仍在继续。可以自由叙述行动，也可以先选一条快捷灵感。'
                : opportunities <= 0
                    ? '今日剩余机缘为零；已有存档会保留，之后仍可登录查看。'
                    : '已有梦境会自动保存；每开启一世消耗一道机缘，其余时候可自由安排。';
    const name = life && typeof life['姓名'] === 'string' ? life['姓名'] : (state.is_in_trial ? '本世旅人' : '尚未入梦');
    const stones = life && life['灵石'] !== undefined && life['灵石'] !== null ? String(life['灵石']) : '—';
    DOMElements.guidePhase.textContent = phase;
    DOMElements.guideOpportunities.textContent = String(Math.max(0, opportunities));
    DOMElements.guideCharacter.textContent = name;
    DOMElements.guideSpiritStones.textContent = stones;
    DOMElements.guideStatusHint.textContent = hint;
}

function renderValue(container, value, level = 0) {
    if (Array.isArray(value)) {
        value.forEach(item => renderValue(container, item, level + 1));
    } else if (typeof value === 'object' && value !== null) {
        const subContainer = document.createElement('div');
        subContainer.style.paddingLeft = `${level * 10}px`;
        Object.entries(value).forEach(([key, val]) => {
            const propDiv = document.createElement('div');
            propDiv.classList.add('property-item');
            const keySpan = document.createElement('span');
            keySpan.classList.add('property-key');
            keySpan.textContent = `${key}: `;
            propDiv.appendChild(keySpan);
            renderValue(propDiv, val, level + 1);
            subContainer.appendChild(propDiv);
        });
        container.appendChild(subContainer);
    } else {
        const valueSpan = document.createElement('span');
        valueSpan.classList.add('property-value');
        valueSpan.textContent = value;
        container.appendChild(valueSpan);
    }
}

function renderCharacterStatus() {
    const { current_life } = appState.gameState;
    const container = DOMElements.characterStatus;
    container.innerHTML = '';

    if (!current_life) {
        container.textContent = '静待天命...';
        return;
    }

    Object.entries(current_life).forEach(([key, value]) => {
        const details = document.createElement('details');
        const summary = document.createElement('summary');
        summary.textContent = key;
        details.appendChild(summary);
        const content = document.createElement('div');
        content.classList.add('details-content');
        renderValue(content, value);
        details.appendChild(content);
        container.appendChild(details);
    });
}

function checkAndShowRollEvent() {
    const rollEvent = appState.gameState?.roll_event;
    if (rollEvent && rollEvent.id && rollEvent.id !== appState.lastRollEventId) {
        appState.lastRollEventId = rollEvent.id;
        renderRollEvent(rollEvent);
    }
}

function renderRollEvent(rollEvent) {
    DOMElements.rollType.textContent = `判定: ${rollEvent.type}`;
    DOMElements.rollTarget.textContent = `(<= ${rollEvent.target})`;
    DOMElements.rollOutcome.textContent = rollEvent.outcome;
    DOMElements.rollOutcome.className = `outcome-${rollEvent.outcome}`;
    DOMElements.rollValue.textContent = rollEvent.result;
    DOMElements.rollResultDisplay.classList.add('hidden');
    DOMElements.rollOverlay.classList.remove('hidden');
    setTimeout(() => DOMElements.rollResultDisplay.classList.remove('hidden'), 1000);
    setTimeout(() => DOMElements.rollOverlay.classList.add('hidden'), 3000);
}

// --- Modifier Panel ---
function openModifierPanel() {
    if (!canUseModifier()) return;
    renderGuideState();
    if (canUseModifier()) {
        DOMElements.modOpportunities.value = appState.gameState.opportunities_remaining ?? 0;
        DOMElements.modInTrial.checked = !!appState.gameState.is_in_trial;
        DOMElements.modDailySuccess.checked = !!appState.gameState.daily_success_achieved;
        DOMElements.modPunishment.checked = false;
        DOMElements.modProcessing.checked = false;
        characterEditor = CharacterEditor.mount(DOMElements.characterEditor, appState.gameState.current_life);
        DOMElements.modifierFeedback.textContent = '';
        DOMElements.modifierApply.disabled = false;
    }
    DOMElements.modifierPanel.classList.remove('hidden');
    DOMElements.modifierPanel.setAttribute('aria-hidden', 'false');
    document.body.classList.add('guide-open');
    DOMElements.modifierClose.focus();
}

function closeModifierPanel() {
    DOMElements.modifierPanel.classList.add('hidden');
    DOMElements.modifierPanel.setAttribute('aria-hidden', 'true');
    document.body.classList.remove('guide-open');
    if (!DOMElements.guideHeaderButton.classList.contains('hidden')) DOMElements.guideHeaderButton.focus();
    else DOMElements.actionInput.focus();
}

function applyModifierChanges() {
    if (!canUseModifier() || modifierSavePending) return;
    const stateData = {};
    
    const newOpportunities = parseInt(DOMElements.modOpportunities.value, 10);
    if (!isNaN(newOpportunities) && newOpportunities !== appState.gameState.opportunities_remaining) {
        stateData.opportunities_remaining = newOpportunities;
    }
    if (DOMElements.modInTrial.checked !== !!appState.gameState.is_in_trial) {
        stateData.is_in_trial = DOMElements.modInTrial.checked;
    }
    if (DOMElements.modDailySuccess.checked !== !!appState.gameState.daily_success_achieved) {
        stateData.daily_success_achieved = DOMElements.modDailySuccess.checked;
    }
    if (DOMElements.modPunishment.checked) {
        stateData.pending_punishment = null;
    }
    if (DOMElements.modProcessing.checked) {
        stateData.is_processing = false;
    }
    try {
        if (characterEditor?.draft.dirty) stateData.current_life = characterEditor.getValue();
    } catch (error) { DOMElements.modifierFeedback.textContent = error.message; return; }

    if (Object.keys(stateData).length === 0) {
        DOMElements.modifierFeedback.textContent = '没有新的修改。';
        return;
    }
    const payload = JSON.stringify({ action: '__modifier_update__', state_data: stateData });
    if (new TextEncoder().encode(payload).byteLength > MAX_MODIFIER_MESSAGE_BYTES) {
        DOMElements.modifierFeedback.textContent = '角色资料超过单次保存上限 2 MiB，请减少故事事件或分批调整。';
        return;
    }
    modifierSavePending = stateData;
    DOMElements.modifierApply.disabled = true;
    DOMElements.modifierFeedback.textContent = '正在保存，请稍候…';
    if (!socketManager.sendModifierUpdate(stateData)) { finishModifierSave(false, '连接已断开，请重连后保存。'); return; }
    modifierSaveTimer = setTimeout(() => finishModifierSave(false, '尚未收到保存确认，请检查连接后重试。'), 15000);
}

function canUseModifier() {
    return appState.gameState?.username === 'god' && appState.gameState.modifier_allowed === true && appState.gameState.modifier_mode === true;
}
function verifyModifierSave() {
    if (!modifierSavePending) return;
    const same = (a, b) => {
        if (a === b) return true;
        if (a == null || b == null || typeof a !== 'object' || typeof b !== 'object') return false;
        const keys = Object.keys(a);
        return keys.length === Object.keys(b).length && keys.every(key => Object.prototype.hasOwnProperty.call(b, key) && same(a[key], b[key]));
    };
    if (Object.entries(modifierSavePending).every(([key, value]) => same(appState.gameState[key], value))) finishModifierSave(true, '已保存。角色与存档已更新。');
}
function finishModifierSave(success, message) {
    clearTimeout(modifierSaveTimer);
    const submitted = modifierSavePending;
    modifierSavePending = null;
    DOMElements.modifierApply.disabled = false;
    DOMElements.modifierFeedback.textContent = message;
    if (success && characterEditor && submitted && Object.prototype.hasOwnProperty.call(submitted, 'current_life') &&
        JSON.stringify(characterEditor.draft.snapshot()) === JSON.stringify(submitted.current_life)) characterEditor.draft.dirty = false;
}

// --- Fullscreen Management ---
function toggleFullscreen() {
    document.body.classList.toggle('app-fullscreen');
    updateFullscreenButton();
}

function updateFullscreenButton() {
    const isFullscreen = document.body.classList.contains('app-fullscreen');
    if (DOMElements.fullscreenButton) {
        DOMElements.fullscreenButton.textContent = isFullscreen ? '⛶' : '⛶';
        DOMElements.fullscreenButton.title = isFullscreen ? '退出全屏' : '全屏模式';
    }
}

// --- Event Handlers ---
function handleLogout() {
    api.logout();
}

function handleAction(actionOverride = null) {
    const action = actionOverride || DOMElements.actionInput.value.trim();
    if (!action) return;

    if (action === "开始试炼") {
        // Allow starting a new trial even if the previous async task is in its finally block
    } else {
        if (appState.gameState && appState.gameState.is_processing) return;
    }

    DOMElements.actionInput.value = '';
    socketManager.sendAction(action);
}

async function handleCreateAccount() {
    DOMElements.loginError.textContent = '';
    DOMElements.recoveryKeyPanel.classList.add('hidden');
    DOMElements.createAccountButton.disabled = true;
    DOMElements.createAccountButton.textContent = '正在创建...';
    try {
        const result = await api.register();
        DOMElements.recoveryKey.textContent = result.recovery_key;
        DOMElements.recoveryKeyPanel.classList.remove('hidden');
        DOMElements.enterGameButton.classList.remove('hidden');
        DOMElements.loginError.textContent = '请先保存恢复密钥，再进入游戏。';
    } catch (error) {
        DOMElements.loginError.textContent = error.message || '创建身份失败，请重试。';
    } finally {
        DOMElements.createAccountButton.disabled = false;
        DOMElements.createAccountButton.textContent = '创建新身份';
    }
}

async function handleLogin() {
    const key = DOMElements.loginKeyInput.value.trim();
    if (!key) {
        DOMElements.loginError.textContent = '请输入密钥。';
        return;
    }
    DOMElements.loginError.textContent = '';
    DOMElements.loginButton.disabled = true;
    DOMElements.loginButton.textContent = '正在登录...';

    try {
        await api.login(key);
        await initializeGame();
    } catch (error) {
        DOMElements.loginError.textContent = error.message || '登录失败，请重试。';
        DOMElements.loginButton.disabled = false;
        DOMElements.loginButton.textContent = '踏入轮回';
    }
}

// --- Initialization ---
async function initializeGame() {
    showLoading(true);
    try {
        const initialState = await api.initGame();
        appState.gameState = initialState;
        render();
        showView('game-view');
        await socketManager.connect();
        console.log("Initialization complete and WebSocket is ready.");
    } catch (error) {
        showView('login-view');
        DOMElements.loginButton.disabled = false;
        DOMElements.loginButton.textContent = '踏入轮回';
        if (error.message !== 'Unauthorized') {
             console.error(`Session initialization failed: ${error.message}`);
        }
    } finally {
        showLoading(false);
    }
}

function init() {
    // 尝试自动登录（如果 cookie 中已有 player_key）
    initializeGame();

    // Setup scroll interrupt listener
    setupScrollInterruptListener(DOMElements.narrativeWindow);

    // Setup event listeners
    DOMElements.logoutButton.addEventListener('click', handleLogout);
    DOMElements.fullscreenButton.addEventListener('click', toggleFullscreen);
    DOMElements.actionButton.addEventListener('click', () => handleAction());
    DOMElements.actionInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') handleAction(); });
    DOMElements.startTrialButton.addEventListener('click', () => handleAction("开始试炼"));

    // Login event listeners
    DOMElements.loginButton.addEventListener('click', handleLogin);
    DOMElements.loginKeyInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') handleLogin(); });
    DOMElements.createAccountButton.addEventListener('click', handleCreateAccount);
    DOMElements.enterGameButton.addEventListener('click', () => initializeGame());
    DOMElements.copyRecoveryKeyButton.addEventListener('click', async () => {
        try {
            await navigator.clipboard.writeText(DOMElements.recoveryKey.textContent);
            DOMElements.copyRecoveryKeyButton.textContent = '已复制';
            setTimeout(() => DOMElements.copyRecoveryKeyButton.textContent = '复制恢复密钥', 2000);
        } catch (_) {
            DOMElements.loginError.textContent = '无法自动复制，请手动选择并保存上方密钥。';
        }
    });

    // 游玩手册：初学者引导、快捷灵感；测试工具仍由 /修改器 后门控制。
    DOMElements.guideToggleButton.addEventListener('click', openModifierPanel);
    DOMElements.guideHeaderButton.addEventListener('click', openModifierPanel);
    DOMElements.modifierClose.addEventListener('click', closeModifierPanel);
    DOMElements.modifierApply.addEventListener('click', applyModifierChanges);
    DOMElements.characterCreate.addEventListener('click', () => {
        if (!canUseModifier() || !characterEditor) return;
        if (appState.gameState.current_life && !window.confirm('创建默认角色资料会替换面板中现有内容，保存后生效。继续吗？')) return;
        characterEditor.create();
        DOMElements.modifierFeedback.textContent = '角色资料已建立在面板中，点击保存后生效。';
    });
    DOMElements.characterClear.addEventListener('click', () => {
        if (!canUseModifier() || !characterEditor || !window.confirm('清空当前角色资料？点击保存后才会生效。')) return;
        characterEditor.clear();
        DOMElements.modifierFeedback.textContent = '已在面板中清空角色资料，点击保存后生效。';
    });
    DOMElements.characterRestoreHealth.addEventListener('click', () => {
        if (!canUseModifier() || !characterEditor) return;
        try { characterEditor.restoreHealth(); DOMElements.modifierFeedback.textContent = '生命值已填满，点击保存后生效。'; }
        catch (error) { DOMElements.modifierFeedback.textContent = error.message; }
    });
    DOMElements.guideStartButton.addEventListener('click', () => {
        closeModifierPanel();
        handleAction('开始试炼');
    });
    document.querySelectorAll('[data-guide-action]').forEach(button => {
        button.addEventListener('click', () => {
            const suggestion = button.getAttribute('data-guide-action');
            if (!suggestion || !appState.gameState?.is_in_trial) return;
            DOMElements.actionInput.value = suggestion;
            closeModifierPanel();
            DOMElements.actionInput.focus();
        });
    });
    DOMElements.modifierPanel.addEventListener('click', event => {
        if (event.target === DOMElements.modifierPanel) closeModifierPanel();
    });
    document.addEventListener('keydown', event => {
        if (event.key === 'Escape' && !DOMElements.modifierPanel.classList.contains('hidden')) closeModifierPanel();
    });
}

// --- Start the App ---
init();