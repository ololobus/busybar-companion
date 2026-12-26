const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(
    path.join(__dirname, "app.busybarcompanion.monitor/scripts/main.js"), "utf8"
);

function launch(serverURL) {
    const frames = [];
    let sample = { router_ms: 0.65, internet_ms: 21.3 };
    let printer = {state: "unconfigured", configured: false};
    let energy = {state: "unconfigured", configured: false};
    let deviceTime = {timestamp: "2026-12-26T18:44:00+01:00"};
    let poll;
    let input;
    let cleared = false;
    let inFlight = 0;
    let maxInFlight = 0;

    const context = vm.createContext({
        console: { error() {} },
        fetch: async (url, options) => {
            if (url.endsWith("/display/draw")) {
                frames.push(JSON.parse(options.body).elements);
                return { ok: true };
            }
            if (url.endsWith("/apps/settings?app_id=app.busybarcompanion.monitor")) {
                return { ok: true, json: async () => ({ values: { server_url: serverURL } }) };
            }
            if (url === "http://localhost/api/time") {
                if (deviceTime instanceof Error) throw deviceTime;
                return {ok: true, json: async () => deviceTime};
            }
            if (url === "http://192.168.1.10:8080/api/v1/printer") {
                if (printer instanceof Error) throw printer;
                return { ok: true, json: async () => printer };
            }
            if (url === "http://192.168.1.10:8080/api/v1/electricity") {
                if (energy instanceof Error) throw energy;
                return { ok: true, json: async () => energy };
            }
            assert.equal(url, "http://192.168.1.10:8080/api/v1/latency");
            inFlight++;
            maxInFlight = Math.max(maxInFlight, inFlight);
            await Promise.resolve();
            inFlight--;
            if (sample instanceof Error) throw sample;
            return { ok: true, json: async () => sample };
        },
        listen: (_, callback) => {
            input = callback;
            return () => { input = undefined; };
        },
        setInterval: (callback, ms) => {
            assert.equal(ms, 5000);
            poll = callback;
            return 1;
        },
        clearInterval: () => { cleared = true; },
        setTimeout: (callback) => callback()
    });
    const ready = vm.runInContext(app, context);
    return {
        ready, frames,
        format: ms => context.formatLatency(ms),
        serverURL: settings => context.serverURL(settings),
        printerEventKey: data => context.printerEventKey(data),
        formatLoss: counts => context.formatLoss(counts),
        renderLoss: data => context.lossFrame(data),
        render: data => context.latencyFrame(data),
        renderPrinter: (data, loading, offset) => context.printerFrame(data, loading, offset),
        formatRemaining: minutes => context.remainingTime(minutes),
        formatAMSTemperature: unit => context.amsTemperature(unit),
        formatAMSHumidity: unit => context.amsHumidity(unit),
        setPrinter: value => { printer = value; },
        setEnergy: value => { energy = value; },
        renderEnergy: (data, time = "18:44") => context.energyFrame(data, time),
        formatClock: value => context.formatClock(value),
        setTime: value => { deviceTime = value; },
        formatPower: value => context.formatPower(value),
        setSample: value => { sample = value; },
        poll: () => poll(),
        hasPoll: () => !!poll,
        maxInFlight: () => maxInFlight,
        stop: () => input({ key: "back", action: "short" }),
        input: event => input(event),
        isCleared: () => cleared
    };
}

function pixels(elements) {
    assert.equal(elements.length, 1);
    const element = elements[0];
    assert.equal(element.type, "xpmbitmap");
    assert.equal(element.x, 0);
    assert.equal(element.y, 0);
    const rows = element.data.split("\n");
    assert.equal(rows[0], "! XPM2");
    const dimensions = rows[1].split(" ").map(Number);
    assert.deepEqual(dimensions, [72, 16, 6, 1]);
    const bitmap = rows.slice(2 + dimensions[2]);
    assert.equal(bitmap.length, 16);
    for (const row of bitmap) {
        assert.equal(row.length, 72);
        assert.match(row, /^[.wbgyr]+$/);
    }
    return bitmap;
}

function top(rows) {
    return rows.slice(0, 7).join("\n");
}

test("renders both RTTs with icons, handles failures, recovers and stops polling", async () => {
    const app = launch("http://192.168.1.10:8080/");
    await app.ready;
    assert.equal(app.format(0.65), "0.7ms");
    assert.equal(app.format(21.3), "21.3ms");
    assert.equal(app.format(null), "∞");
    assert.equal(app.format(99.98), "0.1s");
    assert.equal(app.format(120.5), "0.121s");

    const initial = pixels(app.frames.at(-1));
    assert.equal(initial[1][2], "b"); // router antenna
    assert.equal(initial[3][1], "b"); // shortened antenna, router body starts on row 3
    assert.equal(initial[1][40], "g"); // cloud, bottom-aligned with the digits
    assert.equal(initial[6][10], "w"); // 7-pixel tall digits end on row 6
    assert.ok(initial.slice(7, 8).every(row => /^\.+$/.test(row)));
    assert.ok(!top(pixels(app.frames[0])).includes("r"), "initial loading is not an error");
    assert.match(top(initial), /w/); // digits are rendered

    app.setSample({ router_ms: 0.7, internet_ms: null });
    await app.poll();
    const partial = pixels(app.frames.at(-1));
    assert.notEqual(top(partial), top(initial));

    app.setSample(new Error("network unavailable"));
    await app.poll();
    const offline = pixels(app.frames.at(-1));
    assert.equal(top(offline), top(pixels(app.render({}))));
    assert.match(top(offline), /r/); // red infinity symbols for both readings
    assert.doesNotMatch(top(offline), /w/);
    assert.ok(offline.slice(8).every(row => /^\.+$/.test(row)));

    app.setSample({ router_ms: 0.8, internet_ms: 120.5 });
    await Promise.all([app.poll(), app.poll()]);
    assert.notEqual(top(pixels(app.frames.at(-1))), top(offline));
    assert.equal(app.maxInFlight(), 1);
    const count = app.frames.length;
    await app.poll();
    assert.equal(app.frames.length, count, "unchanged readings do not redraw");

    app.stop();
    assert.equal(app.isCleared(), true);
    await app.poll();
    assert.equal(app.frames.length, count);
});

test("adaptive units fit every reading slot, including cutoff and invalid values", async () => {
    const app = launch("");
    await app.ready;
    const cases = [
        [0, "0.0ms"], [0.65, "0.7ms"], [99.9, "99.9ms"],
        [99.95, "0.1s"], [100, "0.1s"], [125, "0.125s"],
        [999, "0.999s"], [1000, "1s"], [1234, "1.23s"],
        [9999, "10s"], [12340, "12.3s"], [99900, "99.9s"],
        [99901, "∞"], [1000000, "∞"], [null, "∞"], [undefined, "∞"],
        [-1, "∞"], [Infinity, "∞"], [NaN, "∞"]
    ];
    for (const [ms, expected] of cases) {
        assert.equal(app.format(ms), expected);
        const rows = pixels(app.render({ router_ms: ms, internet_ms: ms }));
        for (const row of rows.slice(0, 7)) {
            assert.equal(row[35], ".", "left reading must not reach center gutter");
            assert.equal(row[36], ".", "center gutter must stay blank");
            assert.equal(row[71], ".", "right reading must stay inside the display");
        }
        assert.ok(rows.slice(7, 8).every(row => /^\.+$/.test(row)));
        if (expected === "∞") {
            assert.match(top(rows), /r/);
            assert.doesNotMatch(top(rows), /w/);
        } else {
            assert.match(top(rows), /w/);
            assert.doesNotMatch(top(rows), /r/);
        }
    }
});

function assertBar(rows, bucket, height, color) {
    const x = bucket;
    for (let y = 8; y <= 15; y++) {
        assert.equal(rows[y][x], y >= 16 - height ? color : ".");
    }
}

test("chart fills bars from the bottom and applies absolute color thresholds", async () => {
    const app = launch("");
    await app.ready;
    const points = Array(72).fill(null);
    points[0] = { ms: 10 };
    points[67] = { ms: 50 };
    points[68] = { ms: 51 };
    points[69] = { ms: 100 };
    points[70] = { ms: 120 };
    points[71] = { ms: null, timeout: true };
    const rows = pixels(app.render({
        router_ms: 0.6,
        internet_ms: null,
        internet_history: { bucket_seconds: 10, points }
    }));

    assertBar(rows, 0, 1, "g");
    assertBar(rows, 67, 4, "g");
    assertBar(rows, 68, 4, "y");
    assertBar(rows, 69, 7, "y");
    assertBar(rows, 70, 8, "r");
    assertBar(rows, 71, 8, "r");
    for (let i = 1; i < 67; i++) assertBar(rows, i, 0, ".");
    assert.ok(rows.slice(7, 8).every(row => /^\.+$/.test(row))); // one-pixel padding
});

test("stable RTT fills the chart continuously; timeout takes precedence", async () => {
    const app = launch("");
    await app.ready;
    const points = Array.from({ length: 72 }, () => ({ ms: 20 }));
    const rows = pixels(app.render({ internet_history: { bucket_seconds: 10, points } }));
    for (let i = 0; i < 72; i++) assertBar(rows, i, 4, "g");
    assert.equal(rows[15], "g".repeat(72), "fully populated history reaches both display edges");
    points[71] = { ms: 20, timeout: true };
    const timeout = pixels(app.render({ internet_history: { bucket_seconds: 10, points } }));
    assertBar(timeout, 70, 4, "g");
    assertBar(timeout, 71, 8, "r");
    // An extreme reading is treated like a timeout, without flattening the
    // ordinary RTT columns by increasing the vertical scale.
    points[71] = { ms: 1000000 };
    const extreme = pixels(app.render({ internet_history: { bucket_seconds: 10, points } }));
    assertBar(extreme, 70, 4, "g");
    assertBar(extreme, 71, 8, "r");
});

test("asks for configuration if there is no server URL", async () => {
    const app = launch("");
    await app.ready;
    assert.deepEqual(app.frames.at(-1).map(e => e.text), ["Set server URL", "in app Setup"]);
    assert.equal(app.hasPoll(), false);
});

test("seven-pixel numerals have balanced strokes", async () => {
    const app = launch("");
    await app.ready;
    const glyphs = {
        3: ["www", "..w", "..w", "www", "..w", "..w", "www"],
        5: ["www", "w..", "w..", "www", "..w", "..w", "www"],
        6: ["www", "w..", "w..", "www", "w.w", "w.w", "www"],
        8: ["www", "w.w", "w.w", "www", "w.w", "w.w", "www"]
    };
    for (const [digit, expected] of Object.entries(glyphs)) {
        const rows = pixels(app.render({ router_ms: Number(digit) }));
        assert.deepEqual(rows.slice(0, 7).map(row => row.slice(10, 13)), expected);
        assert.match(rows[7], /^\.+$/);
    }
});

test("every bucket stays exactly one pixel wide as history advances", async () => {
    const app = launch("");
    await app.ready;
    const points = Array(72).fill(null);
    // Check an isolated sample at every possible position in the window.
    for (let i = 0; i < 72; i++) {
        points.fill(null);
        points[i] = { ms: 50 };
        const rows = pixels(app.render({ internet_history: { bucket_seconds: 10, points } }));
        for (const row of rows.slice(8)) {
            assert.equal(row, ".".repeat(i) + "g" + ".".repeat(71 - i));
        }
    }
});

test("old backend history with incompatible intervals is ignored", async () => {
    const app = launch("");
    await app.ready;
    const points = [{ ms: 25 }];
    const rows = pixels(app.render({
        router_ms: 2, internet_ms: 25, internet_history: { bucket_seconds: 5, points }
    }));
    assert.match(top(rows), /w/);
    assert.ok(rows.slice(8).every(row => /^\.+$/.test(row)));
});

test("shorter history from the previous backend remains right-aligned without stretching", async () => {
    const app = launch("");
    await app.ready;
    const points = Array.from({ length: 60 }, () => ({ ms: 20 }));
    const rows = pixels(app.render({ internet_history: { bucket_seconds: 10, points } }));
    assert.equal(rows[15], ".".repeat(12) + "g".repeat(60));
});

test("packet loss shows weighted percentages and a fixed 0–100% chart", async () => {
    const app = launch("");
    await app.ready;
    assert.equal(app.formatLoss({ probes: 60, lost: 1 }), "1.7%");
    assert.equal(app.formatLoss({ probes: 720, lost: 1 }), "0.1%");
    assert.equal(app.formatLoss({ probes: 0, lost: 0 }), "--%");
    assert.equal(app.formatLoss({ probes: 60, lost: 0 }), "0%");
    assert.equal(app.formatLoss({ probes: 60, lost: 60 }), "100%");
    assert.equal(app.formatLoss({ probes: 10, lost: 11 }), "--%");
    const points = Array(72).fill(null);
    points[0] = { probes: 10, lost: 0 };
    points[1] = { probes: 10, lost: 1 };
    points[2] = { probes: 10, lost: 2 };
    points[3] = { probes: 10, lost: 5 };
    points[71] = { probes: 10, lost: 10 };
    const rows = pixels(app.renderLoss({
        internet_loss: { last_minute: { probes: 60, lost: 1 }, window: { probes: 720, lost: 2 } },
        internet_history: { bucket_seconds: 10, points }
    }));
    assertBar(rows, 0, 1, "g");
    assertBar(rows, 1, 1, "y");
    assertBar(rows, 2, 2, "r");
    assertBar(rows, 3, 4, "r");
    assertBar(rows, 4, 0, ".");
    assertBar(rows, 71, 8, "r");
    assert.equal(rows[7], ".".repeat(72));

    // Every value fits its own slot, including 99.9% and 100%.
    for (const counts of [{ probes: 1000, lost: 999 }, { probes: 60, lost: 60 }, { probes: 0, lost: 0 }]) {
        const rows = pixels(app.renderLoss({ internet_loss: { last_minute: counts, window: counts } }));
        for (const row of rows.slice(0, 7)) {
            assert.equal(row[35], ".");
            assert.equal(row[36], ".");
            assert.equal(row[71], ".");
        }
    }
});

test("start, encoder and OK switch screens immediately using cached data", async () => {
    const app = launch("http://192.168.1.10:8080/");
    await app.ready;
    const data = {
        router_ms: 0.7, internet_ms: 24,
        internet_loss: { last_minute: { probes: 60, lost: 2 }, window: { probes: 720, lost: 2 } },
        internet_history: { bucket_seconds: 10, points: [{ ms: 24, probes: 10, lost: 0 }] }
    };
    app.setSample(data);
    await app.poll();
    const latency = pixels(app.frames.at(-1));
    await app.input({ key: "start", action: "press" });
    assert.deepEqual(pixels(app.frames.at(-1)), latency);
    await app.input({ key: "start", action: "short" });
    const loss = pixels(app.frames.at(-1));
    assert.deepEqual(loss, pixels(app.renderLoss(data)));
    assert.notDeepEqual(loss, latency);

    await app.input({ key: "encoder", action: "clockwise", delta: 1 });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "encoder", action: "clockwise", delta: 1 });
    assert.deepEqual(pixels(app.frames.at(-1)), latency);
    await app.input({ key: "encoder", action: "counterclockwise", delta: -1 });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "encoder", action: "counterclockwise", delta: -1 });
    assert.deepEqual(pixels(app.frames.at(-1)), loss);
    await app.input({ key: "ok", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "ok", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), latency);
    await app.input({ key: "ok", action: "short" });
    app.setSample(new Error("network unavailable"));
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderLoss({})));
    app.setSample(data);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), loss);
    app.stop();
});

test("printer renders online, drying, printing, pause, finished, and errors without overflowing", async () => {
    const app = launch("");
    await app.ready;
    assert.equal(app.formatRemaining(0), "0m");
    assert.equal(app.formatRemaining(59), "59m");
    assert.equal(app.formatRemaining(83), "1h23m");
    assert.equal(app.formatRemaining(378), "6h18m");
    assert.equal(app.formatRemaining(null), "--");
    assert.equal(app.formatRemaining(6000), "100h");
    const statuses = [
        { state: "offline" },
        { state: "waiting" },
        { state: "stale" },
        { state: "unconfigured" },
        { state: "idle" },
        { state: "drying", drying: [{ ams_id: "0", filament: "PETG", remaining_minutes: 378 }] },
        { state: "printing", progress: 42, remaining_minutes: 83, model: "CABLE CLIP EXPERIMENT", filament: "PETG" },
        { state: "preparing" },
        { state: "paused", progress: 100, remaining_minutes: 5999, model: "PLATE", filament: "PA6-CF" },
        { state: "finished", model: "MODEL" },
        { state: "failed" },
        { state: "printing", hms_count: 2, progress: 12, remaining_minutes: 62, model: "MODEL", filament: "PLA" },
        { state: "paused", error_code: "05004001" }
    ];
    const frames = statuses.map(s => pixels(app.renderPrinter(s)));
    assert.equal(new Set(frames.map(f => f.join("\n"))).size, frames.length);
    assert.match(top(frames[0]), /r/);
    assert.match(top(frames[4]), /g/);
    assert.match(top(frames[5]), /y/);
    assert.equal(frames[6][15], "g".repeat(30) + ".".repeat(42));
    assert.equal(frames[8][15], "g".repeat(72));
    assert.match(top(frames[12]), /r/);
    const scrolled = pixels(app.renderPrinter(statuses[6], false, 3));
    assert.notDeepEqual(scrolled.slice(8,15), frames[6].slice(8,15));
    assert.deepEqual(scrolled.slice(0,8), frames[6].slice(0,8));
    assert.equal(scrolled[15], frames[6][15]);
});

test("printer gets its own cached endpoint, failures do not affect the network screens", async () => {
    const app = launch("http://192.168.1.10:8080/");
    const status = { state: "drying", drying: [{ filament: "PETG", remaining_minutes: 66 }] };
    app.setPrinter(status);
    await app.ready;
    const network = pixels(app.frames.at(-1));
    await app.input({ key: "start", action: "short" });
    await app.input({ key: "start", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(status)));
    app.setSample(new Error("network endpoint down"));
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(status)));
    app.setPrinter(new Error("printer endpoint down"));
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(null)));
    app.setSample({router_ms:0.65, internet_ms:21.3});
    await app.poll();
    await app.input({ key: "start", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), network);
    app.stop();
});

test("idle AMS environment has separate rows and missing readings are not fake humidity percentages", async () => {
    const app = launch("");
    await app.ready;
    assert.equal(app.formatAMSTemperature({temperature_c: 24.5}), "24.5°C");
    assert.equal(app.formatAMSTemperature({temperature_c: 0}), "0.0°C");
    assert.equal(app.formatAMSTemperature({temperature_c: null}), "--°C");
    assert.equal(app.formatAMSHumidity({humidity_percent: 28, humidity_level: 3}), "28%");
    assert.equal(app.formatAMSHumidity({humidity_level: 4}), "L4");
    assert.equal(app.formatAMSHumidity({humidity_percent: 0}), "0%");
    assert.equal(app.formatAMSHumidity({humidity_percent: 255}), "--%");
    const ams = [{id:"0", temperature_c:24.5, humidity_percent:28}, {id:"1", temperature_c:25.2, humidity_percent:12}];
    const idle = pixels(app.renderPrinter({state:"idle", ams}));
    const changed = pixels(app.renderPrinter({state:"idle", ams:[ams[0], {...ams[1], humidity_percent:14}]}));
    assert.deepEqual(idle.slice(0,8), changed.slice(0,8), "A2 update must not change the A1 row");
    assert.notDeepEqual(idle.slice(8), changed.slice(8));
    assert.match(top(idle), /g/); // P2S label
    assert.match(top(idle), /w/); // temperature
    assert.match(top(idle), /b/); // unit and humidity
    assert.match(idle[7], /^\.+$/);
    assert.match(idle[15], /^\.+$/);
    const worstCase = pixels(app.renderPrinter({
        state:"idle",
        ams:[{id:"0", temperature_c:-40, humidity_percent:100}, {id:"1",temperature_c:100,humidity_percent:100}]
    }));
    for (const row of worstCase.filter((_,i) => i !== 7 && i !== 15)) {
        // Reserved separator columns must remain black even with max widths.
        assert.equal(row[16], ".");
        assert.equal(row[25], ".");
        assert.equal(row[26], ".");
        assert.equal(row[52], ".");
        assert.equal(row[53], ".");
        assert.equal(row[54], ".");
    }
});

test("drying displays readings from the identified AMS, not the first AMS", async () => {
    const app = launch("");
    await app.ready;
    const ams = [{id:"0", temperature_c:24.5, humidity_percent:28},{id:"1",temperature_c:54.7,humidity_percent:12}];
    const drying = {state:"drying", ams, drying:[{ams_id:"1",remaining_minutes:378,filament:"PETG"}]};
    const frame = pixels(app.renderPrinter(drying));
    assert.deepEqual(pixels(app.renderPrinter({...drying, ams:[ams[1], ams[0]]})), frame);
    assert.deepEqual(pixels(app.renderPrinter({...drying, ams:[{...ams[0],temperature_c:35}, ams[1]]})), frame);
    const updated = pixels(app.renderPrinter({...drying, ams:[ams[0], {...ams[1],humidity_percent:9}]}));
    assert.deepEqual(updated.slice(0,8), frame.slice(0,8));
    assert.notDeepEqual(updated.slice(8), frame.slice(8));
    const missing = pixels(app.renderPrinter({...drying, ams:[ams[0]]}));
    assert.notDeepEqual(missing.slice(8), frame.slice(8));
    assert.deepEqual(missing, pixels(app.renderPrinter({...drying, ams:[]})));
});

test("auto-switches once per observed printer state transition, without stealing the screen on unchanged data or reconnect", async () => {
    const app = launch("http://192.168.1.10:8080/");
    app.setPrinter({state:"idle"});
    await app.ready;
    const network = pixels(app.frames.at(-1)); // first live status is only the baseline
    const print = {state:"printing",progress:42,remaining_minutes:80,model:"CLIP"};
    app.setPrinter(print);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(print)));
    await app.input({key:"start",action:"short"});
    assert.deepEqual(pixels(app.frames.at(-1)), network);
    const newer = {...print,progress:43};
    app.setPrinter(newer);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), network);
    for (const unavailable of [new Error("unavailable"),{state:"offline"},{state:"waiting"},{state:"stale"},newer]) {
        app.setPrinter(unavailable);
        await app.poll();
        assert.deepEqual(pixels(app.frames.at(-1)), network);
    }
    const done = {state:"finished",model:"CLIP"};
    app.setPrinter(done);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(done)));
    await app.input({key:"start",action:"short"});
    const idle = {state:"idle"};
    app.setPrinter(idle);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(idle)));
    await app.input({key:"start",action:"short"});
    const drying = {state:"drying",drying:[{ams_id:"1",remaining_minutes:378,filament:"PETG"}]};
    app.setPrinter(drying);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(drying)));
    await app.input({key:"start",action:"short"});
    app.setPrinter({...drying,drying:[{...drying.drying[0],remaining_minutes:377}]});
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), network);
    const otherDrying = {...drying,drying:[{...drying.drying[0],ams_id:"0"}]};
    app.setPrinter(otherDrying);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(otherDrying)));
    await app.input({key:"start",action:"short"});
    const error = {...otherDrying,error_code:"05004001"};
    app.setPrinter(error);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(error)));
    await app.input({key:"start",action:"short"});
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), network);
    app.stop();
});

test("electricity screen shows watts, kilowatts and all 72 chart pixels", async () => {
    const app = launch("http://192.168.1.10:8080/");
    const points = Array(72).fill(250);
    points[0] = 100;
    points[1] = null;
    points[71] = 500;
    const energy = {configured:true,state:"online",power_w:1234,history:{bucket_seconds:1200,points}};
    app.setEnergy(energy);
    await app.ready;
    assert.equal(app.formatPower(999), "999W");
    assert.equal(app.formatPower(1234), "1.23kW");
    assert.equal(app.formatPower(null), "--W");
    const rows = pixels(app.renderEnergy(energy));
    assertBar(rows,0,2,"b");
    assertBar(rows,1,0,".");
    assertBar(rows,2,4,"b");
    assertBar(rows,71,8,"b");
    assert.equal(rows[7], ".".repeat(72));
    const network = pixels(app.frames.at(-1));
    await app.input({key:"encoder",action:"counterclockwise"});
    assert.deepEqual(pixels(app.frames.at(-1)),rows);
    await app.input({key:"start",action:"short"});
    assert.deepEqual(pixels(app.frames.at(-1)),network);
    await app.input({key:"encoder",action:"counterclockwise"});
    app.setEnergy(new Error("offline"));
    await app.poll();
    assert.match(top(pixels(app.frames.at(-1))),/r/);
    app.setEnergy(energy);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)),rows);
    app.setEnergy({configured:false,state:"unconfigured"});
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)),network);
    app.stop();
});

test("electricity clock uses device local time and updates even when the backend fails", async () => {
    const app = launch("http://192.168.1.10:8080/");
    const energy = {configured:true,state:"online",power_w:1234};
    app.setEnergy(energy);
    await app.ready;
    assert.equal(app.formatClock({timestamp:"2026-06-02T03:04:59+02:00"}), "03:04");
    assert.equal(app.formatClock({timestamp:"2026-12-26T00:00:00+01:00"}), "00:00");
    assert.equal(app.formatClock({timestamp:"2026-12-26T23:59:59Z"}), "23:59");
    assert.equal(app.formatClock({timestamp:"2026-12-26T24:59:00+01:00"}), "--:--");
    assert.equal(app.formatClock({timestamp:"invalid"}), "--:--");
    assert.equal(app.formatClock(null), "--:--");
    await app.input({key:"encoder",action:"counterclockwise"});
    const before = pixels(app.frames.at(-1));
    assert.deepEqual(before, pixels(app.renderEnergy(energy, "18:44")));
    app.setTime({timestamp:"2026-12-26T18:45:00+01:00"});
    await app.poll();
    const after = pixels(app.frames.at(-1));
    assert.notDeepEqual(before, after);
    assert.deepEqual(after, pixels(app.renderEnergy(energy, "18:45")));
    // Only the clock area changes when the measurement stays unchanged.
    assert.deepEqual(before.map(row => row.slice(0, 50)), after.map(row => row.slice(0, 50)));
    app.setEnergy(new Error("offline"));
    app.setTime({timestamp:"2026-12-26T18:46:00+01:00"});
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderEnergy(null, "18:46")));
    app.setTime(new Error("clock unavailable"));
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderEnergy(null, "--:--")));
    app.stop();
});

test("server settings reject credentials and non-base URLs", async () => {
    const app = launch("");
    await app.ready;
    assert.equal(app.serverURL(null), "");
    assert.equal(app.serverURL({}), "");
    for (const value of ["https://user:password@example.com", "http://host?x=1",
        "http://host#fragment", "http://host/path", "http://host:99999",
        "http://host:0", "http://host name", "ftp://host", 123]) {
        assert.equal(app.serverURL({values:{server_url:value}}), "");
    }
    for (const value of ["http://192.168.1.10:8080", "https://companion.local",
        "http://[fd00::1]:8080"]) {
        assert.equal(app.serverURL({values:{server_url:" " + value + "/ "}}), value);
    }
});

test("printer treats changed HMS codes as events, not reordered codes", async () => {
    const app = launch("");
    await app.ready;
    const a = {state:"idle", hms_count:2, hms_codes:["A", "B"]};
    assert.equal(app.printerEventKey(a), app.printerEventKey({...a, hms_codes:["B","A"]}));
    assert.notEqual(app.printerEventKey(a), app.printerEventKey({...a, hms_codes:["A","C"]}));
    assert.notEqual(app.printerEventKey(a), app.printerEventKey({...a, hms_count:3}));
});
