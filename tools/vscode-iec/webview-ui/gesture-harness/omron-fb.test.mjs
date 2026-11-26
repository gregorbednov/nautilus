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
		{ name: 'END', line: 20, terminal: true, elements: [{ kind: 'fn', fn: 'END', text: 'END' }], coils: [] }
	]
};
const deliverModel = (b, version) => deliver(b, { type: 'ldModel', model, version, title: 'p.cxt' });
const picker = '[aria-label="Omron Function Blocks"]';
const button = '[title="Omron Function Blocks"]';
const edits = async b => (await posted(b)).filter(message => message.type === 'omronEditRung');

test('CXT hides the terminal END rung and keeps it as an insertion target', async () => {
	await withPage(async b => {
		await deliver(b, { type: 'ldModel', model: { ...model, rungs: model.rungs.slice(1) }, version: 8, title: 'p.cxt' });
		const terminal = () => b.eval(`!!document.querySelector('[data-kind="rung"][data-id="END"]')`);
		const toggle = '[aria-label="Show terminal END rung"]';
		assert.equal(await terminal(), false);
		await clickAt(b, await center(b, toggle));
		await waitUntil(terminal);
		await clickAt(b, await center(b, toggle));
		await waitUntil(async () => !(await terminal()));

		await reset(b);
		await clickAt(b, await center(b, '[title="Add a rung at the bottom"]'));
		const [edit] = await opsPosted(b, edits, 1);
		assert.equal(edit.path, path + '.R[1]');
		assert.equal(edit.op.type, 'addRung');
	});
});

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
		const fbTypes = ['TON', 'CTU', 'TOF', 'R_TRIG', 'SR', 'RS', 'Custom'].map(name => ({ name, prefix: 'b', user: name === 'Custom' }));
		const ldModel = { name: 'Main', omronTarget: '/workspace', fbTypes, omronInstructions: [timer('TIM')], rungs: [rung] };
		await deliver(b, { type: 'ldModel', version: 1, title: 'main.ld', model: ldModel });
		await clickAt(b, await center(b, '[data-id="FB…"]'));
		const choices = () => b.eval("[...document.querySelectorAll('.fbpick [data-type]')].map(row => row.dataset.type).sort()");
		assert.deepEqual(await choices(), ['Custom', 'TIM', 'TON']);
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
		await deliver(b, { type: 'model', title: 'main.fbd', model: { name: 'Main', fbTypes, omronInstructions: [timer('TIMX')], nodes: [], edges: [] } });
		await clickAt(b, await center(b, 'button[title^="Insert an instruction"]'));
		await clickAt(b, await center(b, '.item[data-id="function block"]'));
		assert.deepEqual(await choices(), ['Custom', 'TIMX', 'TON']);
		await chooseNative(b, 'TIMX', ['Gate', '3', '10'], '550');
		const fbd = async b => (await posted(b)).filter(message => message.type === 'edit' && message.op.type === 'insertCJ1');
		const [fbdEdit] = await opsPosted(b, fbd, 1);
		assert.equal(fbdEdit.op.mnemonic, 'TIMX');
		assert.equal(fbdEdit.op.args, 'Gate, 3, 10');
	});
});

for (const name of ['TIM', 'TIMX']) {
	test(`${name}: live completion and input power are independent in LD and FBD`, async () => {
		await withPage(async b => {
			const call = 'CJ1_' + name;
			const instructions = [timer(name)];
			for (const lang of ['ld', 'fbd']) {
				const resource = 'file:///workspace/main.' + lang;
				const sample = (gate, q, fresh = true) => deliver(b, {
					type: 'liveValues', resource, readOnly: true, enabled: true, fresh,
					values: fresh ? { gate, __cj1_timer_10: { Q: q } } : {},
				});
				const block = lang === 'ld' ? '[data-kind="native"]' : '[data-kind="node"][data-id="b:n.1"]';
				const inputWire = lang === 'ld' ? '.w.on' : '[data-kind="edge"][data-id="v:Gate->b:n.1:1"].powered';
				const lit = () => b.eval(`document.querySelector('${block}')?.classList.contains('${lang === 'ld' ? 'on' : 'live-true'}') ?? false`);
				if (lang === 'ld') {
					await deliver(b, { type: 'ldModel', resource, model: { name: 'Main', omronInstructions: instructions, rungs: [
						{ name: 'clock', line: 5, elements: [{ kind: 'contact', ref: 'Gate' }, { kind: 'native', fn: call, args: '16#A, 10' }], coils: [] },
					] } });
				} else {
					await deliver(b, { type: 'model', resource, model: { name: 'Main', omronInstructions: instructions, nodes: [
						{ id: 'v:Gate', kind: 'input', label: 'Gate', layer: 0 },
						{ id: 'k:0', kind: 'input', label: '16#A', src: {text: '16#A'}, layer: 0 },
						{ id: 'b:n.1', kind: 'block', label: name, call, inputs: ['1', '2'], layer: 1 },
					], edges: [{ from: 'v:Gate', to: 'b:n.1', toPin: '1' }, { from: 'k:0', to: 'b:n.1', toPin: '2' }] } });
				}
				await sample(true, false);
				await waitUntil(() => b.eval(`!!document.querySelector('${inputWire}')`));
				assert.equal(await lit(), false);
				await sample(true, true);
				await waitUntil(lit);
				await sample(false, true);
				if (lang === 'fbd') await waitUntil(async () => !await b.eval(`!!document.querySelector('${inputWire}')`));
				assert.equal(await lit(), true, 'completion flag is read independently of input');
				await sample(false, true, false);
				await waitUntil(async () => !await lit());
			}
		});
	});
}
