/* Character sheet editor: native form controls for every nested character field. */
(function (root) {
    'use strict';
    const copy = value => value === undefined ? null : structuredClone(value);
    const isRecord = value => value !== null && typeof value === 'object' && !Array.isArray(value);
    const own = (object, key) => Object.prototype.hasOwnProperty.call(object, key);
    const put = (object, key, value) => Object.defineProperty(object, key, {
        value, writable: true, enumerable: true, configurable: true,
    });
    const defaults = () => ({
        '姓名': '新梦旅人', '性别': '未设定', '灵石': 1, '生命值': 100, '最大生命值': 100,
        '出身': '', '外貌': '', '服饰': '', '位置': '', '初始天赋': '',
        '属性': { '根骨': 50, '悟性': 50, '气运': 50 }, '物品': [], '状态效果': [], '故事事件': [],
    });
    const initialValue = type => ({ text: '', number: 0, boolean: false, object: {}, list: [], empty: null })[type];

    class CharacterDraft {
        constructor(value) { this.value = copy(value); this.dirty = false; }
        get(path) { return path.reduce((value, key) => value == null ? undefined : value[key], this.value); }
        set(path, value) {
            if (!path.length) this.value = copy(value);
            else {
                const parent = this.get(path.slice(0, -1));
                if (parent === null || typeof parent !== 'object') throw new Error('找不到这个角色字段，请重新打开面板。');
                put(parent, path[path.length - 1], copy(value));
            }
            this.dirty = true;
        }
        remove(path) {
            const parent = this.get(path.slice(0, -1));
            if (Array.isArray(parent)) parent.splice(Number(path[path.length - 1]), 1);
            else if (parent) delete parent[path[path.length - 1]];
            this.dirty = true;
        }
        addField(path, name, type) {
            const target = this.get(path);
            if (!isRecord(target)) throw new Error('这里只能添加到一组资料中。');
            name = name.trim();
            if (!name) throw new Error('请填写字段名称，例如：修为。');
            if (own(target, name)) throw new Error('这个字段已经存在，请直接修改原有字段。');
            put(target, name, initialValue(type)); this.dirty = true;
        }
        addItem(path) {
            const list = this.get(path);
            if (!Array.isArray(list)) return;
            const last = list[list.length - 1];
            let item = '';
            if (isRecord(last)) {
                item = {};
                for (const [key, value] of Object.entries(last)) {
                    put(item, key, typeof value === 'number' ? (key === '数量' ? 1 : 0) :
                        Array.isArray(value) ? [] : isRecord(value) ? copy(value) : typeof value === 'boolean' ? false : '');
                }
            } else if (!list.length && String(path[path.length - 1]).includes('物品')) item = { '名称': '', '数量': 1, '描述': '' };
            else if (typeof last === 'number') item = 0;
            else if (typeof last === 'boolean') item = false;
            list.push(item); this.dirty = true;
        }
        create() { this.set([], defaults()); }
        clear() { this.set([], null); }
        snapshot() { return copy(this.value); }
        restoreHealth() {
            if (!isRecord(this.value)) throw new Error('请先创建或进入一个角色。');
            const max = Number(this.value['最大生命值']);
            if (!Number.isFinite(max) || max <= 0) throw new Error('请先填写大于零的最大生命值。');
            this.set(['生命值'], max);
        }
    }

    function mount(container, value) {
        const draft = new CharacterDraft(value);
        const node = (tag, className, text) => {
            const element = document.createElement(tag);
            if (className) element.className = className;
            if (text !== undefined) element.textContent = text;
            return element;
        };
        const button = (text, className, action) => {
            const element = node('button', className, text); element.type = 'button';
            element.addEventListener('click', action); return element;
        };
        const report = text => { const status = document.getElementById('modifier-feedback'); if (status) status.textContent = text; };
        const rerender = () => {
            const expanded = new Map([...container.querySelectorAll('details[data-character-path]')].map(group => [group.dataset.characterPath, group.open]));
            container.replaceChildren(); renderRoot();
            for (const group of container.querySelectorAll('details[data-character-path]')) {
                if (expanded.has(group.dataset.characterPath)) group.open = expanded.get(group.dataset.characterPath);
            }
        };
        const addControls = (path, parent) => {
            const form = node('div', 'character-add-field');
            const name = node('input'); name.type = 'text'; name.placeholder = '新字段名称'; name.maxLength = 80;
            name.setAttribute('aria-label', `${path.join(' / ') || '角色'}新增字段名称`);
            const type = node('select'); type.setAttribute('aria-label', '新字段内容类型');
            for (const [value, label] of [['text', '文字'], ['number', '数值'], ['boolean', '开关'], ['object', '分组'], ['list', '列表']]) {
                const option = node('option', '', label); option.value = value; type.append(option);
            }
            form.append(name, type, button('添加字段', 'character-tool-button', () => {
                try { draft.addField(path, name.value, type.value); rerender(); report('字段已添加，点击保存修改后生效。'); }
                catch (error) { report(error.message); }
            }));
            parent.append(form);
        };
        const field = (name, value, path, parent, allowDelete) => {
            const isGroup = Array.isArray(value) || isRecord(value);
            const row = node(isGroup ? 'details' : 'div', isGroup ? 'character-group' : 'character-form-field');
            if (isGroup) {
                row.dataset.characterPath = path.map(part => encodeURIComponent(String(part))).join('/');
                row.open = path.length <= 2;
                const summary = node('summary'); summary.append(node('strong', '', name), node('span', 'character-count', `${Object.keys(value).length} 项`));
                row.append(summary);
                row.addEventListener('toggle', () => { row.dataset.expanded = String(row.open); });
                const contents = node('div', 'character-group-content');
                for (const [key, child] of Object.entries(value)) field(Array.isArray(value) ? `第 ${Number(key) + 1} 项` : key, child, path.concat(Array.isArray(value) ? Number(key) : key), contents, true);
                if (Array.isArray(value)) contents.append(button('＋ 添加一项', 'character-tool-button', () => { draft.addItem(path); rerender(); }));
                else addControls(path, contents);
                if (allowDelete) contents.append(button(`移除${name}`, 'character-remove-button', () => { draft.remove(path); rerender(); }));
                row.append(contents);
            } else {
                const label = node('label', 'character-field-label', name);
                const id = 'character-field-' + path.map(part => encodeURIComponent(String(part))).join('-');
                label.htmlFor = id;
                const input = node(typeof value === 'string' && (value.length > 60 || ['外貌', '服饰', '出身', '描述', '初始事件', '初始天赋'].includes(name)) ? 'textarea' : 'input');
                input.id = id;
                input.setAttribute('aria-label', path.join(' / '));
                if (typeof value === 'boolean') { input.type = 'checkbox'; input.checked = value; input.className = 'character-boolean'; }
                else if (typeof value === 'number') { input.type = 'number'; input.step = 'any'; input.value = String(value); }
                else { if (input.tagName === 'INPUT') input.type = 'text'; input.value = value == null ? '' : String(value); if (value === null) input.placeholder = '未设置，填写后启用'; }
                input.addEventListener(typeof value === 'boolean' ? 'change' : 'input', () => {
                    let updated;
                    if (typeof value === 'boolean') updated = input.checked;
                    else if (typeof value === 'number') {
                        if (!input.value.trim() || !Number.isFinite(Number(input.value))) { input.setCustomValidity('请填写有效数字'); return; }
                        input.setCustomValidity(''); updated = Number(input.value);
                    } else updated = input.value;
                    draft.set(path, updated);
                });
                row.append(label, input);
                if (allowDelete) row.append(button('移除', 'character-remove-button', () => { draft.remove(path); rerender(); }));
            }
            parent.append(row);
        };
        const renderRoot = () => {
            if (!isRecord(draft.value)) { container.append(node('p', 'character-empty', '当前没有角色资料。可以先入梦，也可点击下方“创建角色资料”手动建立。')); return; }
            const identity = node('div', 'character-identity-grid');
            for (const [key, value] of Object.entries(draft.value)) {
                const parent = Array.isArray(value) || isRecord(value) ? container : identity;
                field(key, value, [key], parent, true);
            }
            container.prepend(identity);
            addControls([], container);
        };
        rerender();
        return {
            draft,
            getValue() {
                for (const input of container.querySelectorAll('input, textarea, select')) {
                    if (!input.checkValidity()) { input.reportValidity(); throw new Error('请检查角色面板中标出的输入。'); }
                }
                return draft.snapshot();
            },
            create() { draft.create(); rerender(); },
            clear() { draft.clear(); rerender(); },
            restoreHealth() { draft.restoreHealth(); rerender(); },
        };
    }
    const api = { CharacterDraft, mount, defaults };
    if (typeof module !== 'undefined' && module.exports) module.exports = api;
    else root.CharacterEditor = api;
})(typeof globalThis !== 'undefined' ? globalThis : this);
