import { randomUUID } from 'node:crypto';

export function locator(page, spec) {
  if (spec.css) return page.locator(spec.css);
  const options = { exact: spec.exact ?? true };
  if (spec.role) return page.getByRole(spec.role, { ...options, name: spec.name });
  if (spec.label) return page.getByLabel(spec.label, options);
  if (spec.placeholder) return page.getByPlaceholder(spec.placeholder, options);
  if (spec.text) return page.getByText(spec.text, options);
  if (spec.test_id) return page.getByTestId(spec.test_id);
  throw new Error('locator requires exactly one supported strategy');
}

export async function fillForm(page, args, timeout) {
  const deadline = Date.now() + timeout;
  const locations = args.fields.map(field => locator(page, field.locator));
  for (let index = 0; index < locations.length; index++) {
    const kind = await locations[index].evaluate(element => {
      if (element instanceof HTMLSelectElement) return element.multiple ? 'multiselect' : 'combobox';
      if (element instanceof HTMLInputElement && ['checkbox', 'radio'].includes(element.type)) return element.type;
      if (element instanceof HTMLTextAreaElement || element.isContentEditable) return 'textbox';
      if (element instanceof HTMLInputElement && ['text','search','url','tel','email','password','number','date','time','datetime-local','month','week'].includes(element.type)) return 'textbox';
      return 'unsupported';
    }, undefined, { timeout: Math.max(1, deadline - Date.now()) });
    const expected = args.fields[index];
    if ((kind === 'multiselect' ? 'combobox' : kind) !== expected.type) throw new Error(`fields[${index}]: control type is ${kind}`);
    if (kind === 'combobox' && expected.value.length > 1) throw new Error(`fields[${index}]: select does not accept multiple values`);
  }
  const completed = [];
  for (let index = 0; index < locations.length; index++) {
    try {
      if (Date.now() >= deadline) throw new Error('form action timed out');
      const options = { timeout: Math.max(1, deadline - Date.now()) };
      const field = args.fields[index];
      if (field.type === 'textbox') await locations[index].fill(field.value, options);
      else if (field.type === 'checkbox') await locations[index].setChecked(field.value, options);
      else if (field.type === 'radio') await locations[index].check(options);
      else await locations[index].selectOption(field.value, options);
      completed.push(index);
    } catch (error) {
      throw new Error(JSON.stringify({ code: 'form_action_failed', completed, failed: index, message: error.message }));
    }
  }
  return { filled: true, completed };
}

export async function verifyValue(page, args) {
  const actual = await locator(page, args.locator).evaluate(element => {
    if (element instanceof HTMLInputElement && ['checkbox', 'radio'].includes(element.type)) return element.checked;
    if (element instanceof HTMLSelectElement && element.multiple) return [...element.selectedOptions].map(option => option.value);
    if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement || element instanceof HTMLSelectElement) return element.value;
    if (element.isContentEditable) return element.textContent;
    throw new Error('verify_value requires a value-bearing control');
  });
  return { ok: JSON.stringify(actual) === JSON.stringify(args.value), value: actual };
}

export async function verifyList(page, args) {
  const container = locator(page, args.locator);
  if (await container.count() !== 1) throw new Error('list container must match exactly one element');
  const results = [];
  for (const text of args.values) results.push({ text, ok: await container.getByText(text, { exact: true }).isVisible() });
  return { ok: results.every(item => item.ok), results };
}

const actions = new Map();
const pending = new WeakMap();
const MAX_DIALOG_HISTORY = 256;
export function armDialog(page, args, { pageId, timeout }) {
  if (pending.has(page)) throw new Error('dialog_action_conflict: this page already has an armed action');
  if (actions.size >= MAX_DIALOG_HISTORY) {
    const terminal = [...actions].find(([, value]) => value.status !== 'armed');
    if (!terminal) throw new Error('dialog_capacity_exceeded');
    actions.delete(terminal[0]);
  }
  const id = randomUUID();
  const state = { dialog_action_id: id, page_id: pageId, status: 'armed' };
  actions.set(id, state);
  pending.set(page, id);
  const finish = () => {
    clearTimeout(timer);
    page.off('dialog', handle);
    page.off('close', closed);
    pending.delete(page);
  };
  const handle = async dialog => {
    clearTimeout(timer);
    try {
      if (args.action === 'accept') await dialog.accept(args.prompt_text ?? '');
      else await dialog.dismiss();
      Object.assign(state, { status: 'handled', type: dialog.type(), action: args.action });
    } catch (error) { Object.assign(state, { status: 'failed', error: error.message }); }
    finally { finish(); }
  };
  const closed = () => { finish(); state.status = 'cancelled'; };
  const timer = setTimeout(() => { finish(); state.status = 'expired'; }, timeout);
  page.once('dialog', handle);
  page.once('close', closed);
  return { ...state };
}

export function dialogStatus(id) {
  const state = actions.get(id);
  if (!state) throw new Error('not_found: dialog action');
  return { ...state };
}

export async function drag(page, args, timeout) {
  const deadline = Date.now() + timeout;
  const targets = [];
  for (const key of ['start_locator','end_locator']) {
    try {
      const target = locator(page, args[key]);
      await target.waitFor({state:'visible',timeout:Math.max(1,deadline-Date.now())});
      targets.push(target);
    } catch(error) { throw new Error(`${key}: ${error.message}`); }
  }
  await targets[0].dragTo(targets[1],{timeout:Math.max(1,deadline-Date.now())});
  return {dragged:true};
}
