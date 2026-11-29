import assert from 'node:assert/strict';
import test from 'node:test';
import vm from 'node:vm';
import { loadConsoleAsset } from './_console.mjs';

const source = loadConsoleAsset('core.js');
const helper = source.slice(source.indexOf('  function bindSearchInput('), source.indexOf('  function buildVendorPicker('));

function setup(initial = '', autofilled = false) {
  const events = {};
  const states = [];
  const input = {
    id: 'accountFilter', value: initial, autofilled, attributes: {},
    setAttribute(name, value) { this.attributes[name] = value; },
    addEventListener(name, listener) { events[name] = listener; },
    matches(selector) { assert.equal(selector, ':autofill'); return this.autofilled; },
  };
  const scope = vm.createContext({});
  vm.runInContext(helper, scope);
  scope.bindSearchInput(input, () => states.push(input.value));
  return { input, states, emit: (type, extra = {}) => events[type]({ type, ...extra }) };
}

test('密码管理器通过输入事件或 CSS 动画填入的用户名不会成为筛选条件', () => {
  for (const event of ['input', 'change', 'animationstart']) {
    const state = setup();
    state.input.value = 'Gemini';
    state.input.autofilled = true;
    state.emit(event, { animationName: 'console-search-autofill' });
    assert.equal(state.input.value, '');
    assert.deepEqual(state.states, ['']);
  }
});

test('初始化前已自动填入的用户名会被清除', () => {
  const state = setup('saved-login-name', true);
  assert.equal(state.input.value, '');
  assert.deepEqual(state.states, ['']);
  assert.equal(state.input.type, 'search');
  assert.equal(state.input.autocomplete, 'off');
});

test('用户手动搜索 Gemini、编辑和清空仍会正常触发筛选', () => {
  const state = setup();
  for (const value of ['Gemini', '千问', '']) {
    state.input.value = value;
    state.emit('input');
  }
  assert.deepEqual(state.states, ['Gemini', '千问', '']);
  state.emit('animationstart', { animationName: 'unrelated-animation' });
  state.emit('animationstart', { animationName: 'console-search-autofill' });
  assert.equal(state.states.length, 3);
});
