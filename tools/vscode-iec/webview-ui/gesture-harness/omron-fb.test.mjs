import assert from 'node:assert/strict';
import { test } from 'node:test';
import { byId, center, clickAt, deliver, esc, opsPosted, posted, reset, waitUntil, withPage } from './diagram-helpers.mjs';

const path = 'Resource[0].Programs.Program[0].Sections.Sec[0].ProgramData';
const feedback = { instance: 'Probe1', enable: 'W0.00', inputs: ['W0.01'], outputs: [] };
const model = {
	name: 'Omron',
	omron: { rows: [] },
	omronFBs: {
		definitions: [{
			name: 'Probe',
			instances: [feedback.instance],
			ports: [{ name: 'Value', type: 'BOOL', usage: 4 }]
		}]
	},
	cxt: {
		10: { path: path + '.R[0]', editable: false, deletable: true, fb: feedback },
		20: { path: path + '.R[1]', editable: false, deletable: false }
	},
	rungs: [
		{ name: 'Call', line: 10, elements: [{ kind: 'contact', ref: feedback.enable },
			{ kind: 'fb', inst: feedback.instance, type: 'Probe', args: 'Value := W0.01', powerIn: 'EN' }], coils: [] },
		{ name: 'END', line: 20, elements: [{ kind: 'fn', fn: 'END', text: 'END' }], coils: [] }
	]
};
const deliverModel = (b, version) => deliver(b, { type: 'ldModel', model, version, title: 'p.cxt' });
const picker = '[aria-label="Omron Function Blocks"]';
const button = '[title="Omron Function Blocks"]';
const edits = async b => (await posted(b)).filter(message => message.type === 'omronEditRung');

test('Omron FB palette inserts a typed graphical call and double-click rebinds it', async () => {
	await withPage(async b => {
		await deliverModel(b, 8);
		await clickAt(b, await center(b, button));
		await clickAt(b, await center(b, '[data-type="Probe"]'));
		await clickAt(b, await center(b, '.fbinsert'));
		await b.eval(`(() => {
			const select = document.querySelector('${picker} select');
			select.value = 'Probe1';
			select.dispatchEvent(new Event('change', { bubbles: true }));
		})()`);
		await waitUntil(() => b.eval(`document.querySelectorAll('${picker} input').length === 2`));
		const labels = await b.eval(`[...document.querySelectorAll('${picker} label')].map(label => label.innerText)`);
		assert.ok(labels.some(label => label.includes('Value · BOOL · In Out')), labels.join('\n'));
		await b.eval(`[...document.querySelectorAll('${picker} input')].forEach((input, index) => {
			input.value = ['W0.08', 'W0.09'][index];
			input.dispatchEvent(new Event('input', { bubbles: true }));
		})`);
		await reset(b);
		await clickAt(b, await center(b, `${picker} [type="submit"]`));
		assert.deepEqual(await opsPosted(b, edits, 1), [{
			type: 'omronEditRung', path: path + '.R[1]', version: 8,
			op: { type: 'insertFBCall', rung: 'END', cxtLine: 20,
				fb: { instance: 'Probe1', enable: 'W0.08', inputs: ['W0.09'], outputs: [] } }
		}]);

		const block = await center(b, byId('fb', feedback.instance));
		await b.dblclick(block.x, block.y);
		await waitUntil(() => b.eval(`!!document.querySelector('${picker} input')`));
		assert.deepEqual(await b.eval(`[...document.querySelectorAll('${picker} input')].map(input => input.value)`),
			['W0.00', 'W0.01']);
		await reset(b);
		await clickAt(b, await center(b, `${picker} [type="submit"]`));
		assert.deepEqual(await opsPosted(b, edits, 1), [{
			type: 'omronEditRung', path: path + '.R[0]', version: 8,
			op: { type: 'rebindFBCall', rung: 'Call', cxtLine: 10, fb: feedback }
		}]);

		await clickAt(b, await center(b, button));
		await esc(b);
		assert.equal(await b.eval(`document.querySelector('${picker}') !== null`), false);
		await clickAt(b, await center(b, button));
		await deliverModel(b, 9);
		assert.equal(await b.eval(`document.querySelector('${picker}') !== null`), false);
	});
});

const timer = (mnemonic) => ({
	mnemonic, call: 'CJ1_' + mnemonic, context: 'timer', aliases: ['TON'],
	number: mnemonic === 'TIMX' ? '550' : undefined,
	timerCounterMode: mnemonic === 'TIMX' ? 'binary' : 'bcd', operands: ['Number', 'Preset'],
	languages: ['ld', 'fbd', 'st', 'cxt'],
	inputs: ['Execution condition', 'N (timer number)', 'SV (set value)'],
	outputs: ['Tn Completion Flag', 'Tn PV'],
});

async function chooseNative(b, mnemonic, values, query = mnemonic) {
	await b.eval(`(() => {
		const input = document.querySelector('.fbfilter');
		input.value = ${JSON.stringify(query)};
		input.dispatchEvent(new Event('input', { bubbles: true }));
	})()`);
	await clickAt(b, await center(b, `[data-type="${mnemonic}"]`));
	await waitUntil(() => b.eval(`document.querySelectorAll('.fbpick .fbargs').length === ${values.length}`));
	await b.eval(`[...document.querySelectorAll('.fbpick .fbargs')].forEach((input, i) => {
		input.value = ${JSON.stringify(values)}[i];
		input.dispatchEvent(new Event('input', { bubbles: true }));
	})`);
	await clickAt(b, await center(b, '.fbinsert'));
}

test('CXT selects a native instruction from Function Blocks', async () => {
	await withPage(async b => {
		const native = {
			...model,
			omronInstructions: [timer('TIM')],
			cxt: {
				...model.cxt,
				20: { ...model.cxt[20], mnemonics: ['LD W0.00', 'MOV D0 D1', 'END'] }
			}
		};
		await deliver(b, { type: 'ldModel', model: native, version: 12, title: 'p.cxt' });
		await clickAt(b, await center(b, button));
		await chooseNative(b, 'TIM', ['W0.01', '3', '#0010']);
		assert.deepEqual(await opsPosted(b, edits, 1), [{
			type: 'omronEditRung',
			path: path + '.R[1]',
			version: 12,
			op: { type: 'insertCxtInstruction', rung: 'END', cxtLine: 20, mnemonics: native.cxt[20].mnemonics,
				mnemonic: 'TIM', operands: ['W0.01', '3', '#0010'] }
		}]);
	});
});

test('LD and FBD insert raw timers through the standard Function Blocks picker', async () => {
	await withPage(async b => {
		const rung = { name: 'timer', line: 10, elements: [{ kind: 'contact', ref: 'Gate' }], coils: [{ kind: 'coil', ref: 'Lamp' }] };
		const ldModel = { name: 'Main', omronInstructions: [timer('TIM')], rungs: [rung] };
		await deliver(b, { type: 'ldModel', version: 1, title: 'main.ld', model: ldModel });
		await clickAt(b, await center(b, '[data-id="FB…"]'));
		await chooseNative(b, 'TIM', ['3', '10'], 'TON');
		const ld = async b => (await posted(b)).filter(message => message.type === 'ldEdit' && message.op.type === 'insertCJ1');
		const [ldEdit] = await opsPosted(b, ld, 1);
		assert.equal(ldEdit.op.rung, 'timer');
		assert.equal(ldEdit.op.mnemonic, 'TIM');
		assert.equal(ldEdit.op.args, '3, 10');

		await deliver(b, { type: 'ldModel', version: 2, title: 'main.ld', model: { ...ldModel, rungs: [{
			...rung, elements: [...rung.elements, { kind: 'native', fn: 'CJ1_TIM', args: '3, 10' }]
		}] } });
		const labels = await b.eval(`[...document.querySelectorAll('[data-kind="native"] text')].map(n => n.textContent)`);
		assert.ok(labels.includes('TIM'), labels.join(', '));
		assert.ok(labels.includes('T3 Completion Flag'), labels.join(', '));

		await reset(b);
		await deliver(b, { type: 'model', title: 'main.fbd', model: { name: 'Main', omronInstructions: [timer('TIMX')], nodes: [], edges: [] } });
		await clickAt(b, await center(b, 'button[title^="Insert an instruction"]'));
		await clickAt(b, await center(b, '.item[data-id="function block"]'));
		await chooseNative(b, 'TIMX', ['Gate', '3', '10'], '550');
		const fbd = async b => (await posted(b)).filter(message => message.type === 'edit' && message.op.type === 'insertCJ1');
		const [fbdEdit] = await opsPosted(b, fbd, 1);
		assert.equal(fbdEdit.op.mnemonic, 'TIMX');
		assert.equal(fbdEdit.op.args, 'Gate, 3, 10');
	});
});
