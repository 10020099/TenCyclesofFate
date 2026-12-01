const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { CharacterDraft } = require('../frontend/character-editor.js');

test('character forms preserve nested objects, arrays, booleans, unknown fields and nulls', () => {
    const input = { '姓名': '林间客', '灵石': 5, '属性': { '根骨': 30, '悟性': 48 }, '物品': [{ '名称': '药草', '数量': 2, '品质': '稀有' }], '状态效果': ['轻伤'], '飞行': false, '隐藏线索': null, '新字段': { '伙伴': { '好感': 12 } } };
    const draft = new CharacterDraft(input);
    draft.set(['灵石'], 999);
    draft.set(['属性', '根骨'], 88);
    draft.set(['物品', 0, '数量'], 3);
    draft.set(['飞行'], true);
    draft.addItem(['物品']);
    draft.set(['物品', 1, '名称'], '回春丹');
    const result = draft.snapshot();
    assert.equal(result['物品'][1]['数量'], 1);
    assert.equal(result['属性']['悟性'], 48);
    assert.equal(result['物品'][0]['品质'], '稀有');
    assert.equal(result['新字段']['伙伴']['好感'], 12);
    assert.equal(result['隐藏线索'], null);
    assert.equal(input['灵石'], 5);
    assert.equal(input['物品'].length, 1);
    assert.equal(draft.dirty, true);
});

test('list creation removal and health restore require no JSON editing', () => {
    const draft = new CharacterDraft(null);
    draft.create();
    draft.set(['生命值'], 10);
    draft.set(['最大生命值'], 125);
    draft.restoreHealth();
    assert.equal(draft.snapshot()['生命值'], 125);
    draft.addItem(['物品']);
    assert.deepEqual(draft.snapshot()['物品'], [{ '名称': '', '数量': 1, '描述': '' }]);
    draft.addField(['属性'], '修为', 'number');
    draft.set(['属性', '修为'], 100);
    draft.remove(['物品', 0]);
    assert.equal(draft.snapshot()['物品'].length, 0);
    assert.throws(() => draft.addField(['属性'], '修为', 'text'), /已经存在/);
    draft.clear();
    assert.equal(draft.snapshot(), null);
});

test('arbitrary names cannot mutate the JavaScript prototype', () => {
    const draft = new CharacterDraft({});
    draft.addField([], '__proto__', 'object');
    draft.set(['__proto__', '污染'], true);
    assert.equal({}['污染'], undefined);
    assert.equal(Object.prototype.hasOwnProperty.call(draft.snapshot(), '__proto__'), true);
});

test('panel entry defaults hidden and has no raw JSON character editor', () => {
    const html = fs.readFileSync(path.join(__dirname, '../frontend/index.html'), 'utf8');
    const js = fs.readFileSync(path.join(__dirname, '../frontend/index.js'), 'utf8');
    assert.match(html, /id="guide-header-button" class="[^"]*hidden/);
    assert.match(html, /class="side-panel-tools hidden" id="modifier-entry"/);
    assert.doesNotMatch(html, /mod-current-life|JSON 编辑/);
    assert.doesNotMatch(js, /modCurrentLife/);
    assert.match(js, /username === 'god'/);
    assert.match(js, /modifier_allowed === true/);
});
