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
        renderOverview: (network, printer, energy, time = "18:44", loading = false, energyEnabled = false) =>
            context.overviewFrame(network, printer, energy, time, loading, loading, energyEnabled),
        formatOverviewLatency: value => context.overviewLatency(value, false),
        formatOverviewPower: value => context.overviewPower(value),
        overviewPrinter: (data, loading = false) => Array.from(context.overviewPrinter(data, loading)),
        textWidth: value => context.textWidth(value),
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
    assert.deepEqual(dimensions, [72, 16, 7, 1]);
    const bitmap = rows.slice(2 + dimensions[2]);
    assert.equal(bitmap.length, 16);
    for (const row of bitmap) {
        assert.equal(row.length, 72);
        assert.match(row, /^[.wbgyro]+$/);
    }
    return bitmap;
}

function top(rows) {
    return rows.slice(0, 7).join("\n");
}

function overviewCell(rows, column, row) {
    const [left, right] = [[0, 24], [27, 50], [53, 72]][column];
    return rows.slice(row * 8, row * 8 + 8).map(line => line.slice(left, right)).join("\n");
}

test("overview is the first screen and independently updates its readings and mini chart", async () => {
    const app = launch("http://192.168.1.10:8080/");
    const network = {
        router_ms: 5.2, internet_ms: 21.3,
        internet_loss: {last_minute:{probes:60,lost:3}, window:{probes:720,lost:1}},
        internet_history: {bucket_seconds:10,points:[{ms:30}]}
    };
    const printer = {state:"idle"};
    const energy = {configured:true,state:"online",power_w:524};
    app.setSample(network);
    app.setPrinter(printer);
    app.setEnergy(energy);
    await app.ready;
    const initial = pixels(app.frames.at(-1));
    assert.deepEqual(initial, pixels(app.renderOverview(network, printer, energy)));
    assert.match(overviewCell(initial, 0, 0), /g/); // internet
    assert.match(overviewCell(initial, 1, 0), /y/); // loss
    assert.match(overviewCell(initial, 2, 0), /w/); // clock
    assert.doesNotMatch(overviewCell(initial, 2, 0), /[bgyr]/); // no clock icon
    assert.match(overviewCell(initial, 0, 1), /g/); // latency history
    assert.match(overviewCell(initial, 1, 1), /y/); // electricity
    assert.match(overviewCell(initial, 2, 1), /g/); // printer

    // Neither the short-term loss nor the router RTT is used by the dashboard.
    const changedMinute = {...network, internet_loss:{...network.internet_loss,last_minute:{probes:60,lost:60}}};
    assert.deepEqual(initial, pixels(app.renderOverview(changedMinute, printer, energy)));
    assert.deepEqual(initial, pixels(app.renderOverview({...network,router_ms:999}, printer, energy)));
    // Only the intended cell changes if one source changes.
    const updates = [
        [0,0,{...network,internet_ms:75},printer,energy,"18:44"],
        [0,1,{...network,internet_history:{bucket_seconds:10,points:[{ms:90}]}},printer,energy,"18:44"],
        [1,0,{...network,internet_loss:{window:{probes:720,lost:50}}},printer,energy,"18:44"],
        [1,1,network,printer,{...energy,power_w:1200},"18:44"],
        [2,0,network,printer,energy,"18:45"],
        [2,1,network,{state:"drying"},energy,"18:44"]
    ];
    for (const [col,row,n,p,e,t] of updates) {
        const updated = pixels(app.renderOverview(n,p,e,t));
        for (let r = 0; r < 2; r++) for (let c = 0; c < 3; c++) {
            const before = overviewCell(initial,c,r);
            const after = overviewCell(updated,c,r);
            if (r === row && c === col) assert.notEqual(after,before);
            else assert.equal(after,before);
        }
    }

    // Integration failures must not hide the rest of the overview.
    app.setEnergy(new Error("meter unavailable"));
    app.setPrinter(new Error("printer unavailable"));
    app.setTime({timestamp:"2026-12-26T18:45:00+01:00"});
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderOverview(network,null,null,"18:45",false,true)));
    app.setSample(new Error("network unavailable"));
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderOverview({},null,null,"18:45",false,true)));
    app.stop();
});

test("overview has green, orange and red cloud thresholds and all cells fit at extreme values", async () => {
    const app = launch("");
    await app.ready;
    const loss = {window:{probes:1000,lost:999}};
    const states = ["idle","preparing","printing","paused","finished","failed","drying","offline","waiting","stale","unconfigured","unknown"];
    const checkGutters = rows => {
        assert.match(rows[7], /^\.+$/);
        assert.match(rows[15].slice(24), /^\.+$/);
        for (const row of rows) for (const x of [24,25,26,50,51,52]) assert.equal(row[x], ".");
    };
    for (const [ms, color] of [[0,"g"],[0.65,"g"],[50,"g"],[50.1,"o"],[100,"o"],[100.1,"r"],[99900,"r"],[null,"r"]]) {
        const rows = pixels(app.renderOverview({internet_ms:ms,router_ms:ms,internet_loss:loss}, {state:"idle"}, {state:"online",power_w:-999},"23:59"));
        assert.ok(rows[1].slice(0,5).includes(color));
        assert.ok(app.textWidth(app.formatOverviewLatency(ms)) <= 18);
        checkGutters(rows);
    }
    for (const state of states) {
        for (const power of [-99999,-12345,-1234,-999,-100,-1,0,999,999.5,1234,10000,99999,100000,null]) {
            assert.ok(app.textWidth(app.formatOverviewPower(power)) <= 19);
            checkGutters(pixels(app.renderOverview(
                {internet_ms:125.7,router_ms:99.9,internet_loss:loss}, {state}, {state:"online",power_w:power},"00:00")));
        }
    }
    assert.equal(app.formatOverviewLatency(0.65), "<1ms");
    assert.equal(app.formatOverviewLatency(21.3), "21ms");
    assert.equal(app.formatOverviewLatency(125.7), "0.13s");
    assert.equal(app.formatOverviewPower(1234), "1.2kW");
    assert.equal(app.formatOverviewPower(-999), "-999W");
});

test("overview displays aligned HH:MM printing and drying durations, with status colors", async () => {
    const app = launch("");
    await app.ready;
    for (const [minutes, expected] of [
        [0, "00:00"], [9, "00:09"], [59, "00:59"], [60, "01:00"],
        [378, "06:18"], [5999, "99:59"], [6000, "99:59"],
        [null, "--:--"], [-1, "--:--"], [1.5, "--:--"], ["60", "--:--"]
    ]) {
        assert.deepEqual(app.overviewPrinter({state:"printing",remaining_minutes:minutes}), [expected,"b"]);
        assert.deepEqual(app.overviewPrinter({state:"drying",drying:[{remaining_minutes:minutes}]}), [expected,"y"]);
        // The countdown has exactly the same glyph positions as the clock.
        for (const [printer, color] of [
            [{state:"printing",remaining_minutes:minutes}, "b"],
            [{state:"drying",drying:[{remaining_minutes:minutes}]}, "y"]
        ]) {
            const rows = pixels(app.renderOverview({}, printer, null, expected));
            const clock = overviewCell(rows, 2, 0);
            const duration = overviewCell(rows, 2, 1);
            assert.equal(duration, clock.replace(/w/g, color));
        }
    }
    for (const units of [
        [{remaining_minutes:90},{remaining_minutes:378}],
        [{remaining_minutes:378},{remaining_minutes:90}],
        [null,{remaining_minutes:378},{remaining_minutes:-1}]
    ]) {
        assert.deepEqual(app.overviewPrinter({state:"drying",drying:units}), ["06:18","y"]);
    }
    assert.deepEqual(app.overviewPrinter({state:"drying"}), ["--:--","y"]);
    assert.deepEqual(app.overviewPrinter({state:"idle"}), ["IDLE","g"]);
    assert.deepEqual(app.overviewPrinter({state:"printing",remaining_minutes:90,error_code:"05004001"}), ["ERROR","r"]);
    assert.deepEqual(app.overviewPrinter({state:"failed"}), ["ERROR","r"]);
    assert.deepEqual(app.overviewPrinter({state:"printing",remaining_minutes:90,hms_count:1}), ["WARN","y"]);
    assert.deepEqual(app.overviewPrinter({state:"paused"}), ["PAUSE","y"]);
});

test("mini latency graph shows the most recent 24 unchanged ten-second buckets", async () => {
    const app = launch("");
    await app.ready;
    const points = Array(72).fill(null);
    points[0] = {ms: 500}; // older spike scales only the full chart
    points[47] = {ms: 90}; // excluded from the mini chart
    points[48] = {ms: 200};
    points[50] = {ms: 50};
    points[55] = {ms: 75};
    points[70] = {ms: 20};
    points[71] = {ms: 20, timeout: true};
    const history = {bucket_seconds:10,points};
    const network = {internet_ms:20,internet_history:history};
    const full = pixels(app.render(network));
    const mini = pixels(app.renderOverview(network,{state:"idle"},{state:"online",power_w:524}));
    assertBar(full, 48, 4, "r");
    assertBar(mini, 0, 8, "r");
    assertBar(mini, 2, 2, "g");
    assertBar(mini, 7, 3, "y");
    assertBar(mini, 22, 1, "g");
    assertBar(mini, 23, 8, "r");
    // Exactly one pixel per bucket, newest on the right, no column from
    // outside the most recent four minutes and no stretching.
    for (let i = 0; i < 72; i++) {
        const samples = Array(72).fill(null);
        samples[i] = {ms:50};
        const rows = pixels(app.renderOverview({internet_history:{bucket_seconds:10,points:samples}}));
        const column = i - 48;
        const expected = column < 0 ? ".".repeat(24) : ".".repeat(column) + "g" + ".".repeat(23 - column);
        for (const row of rows.slice(8)) assert.equal(row.slice(0,24), expected);
    }
    const short = pixels(app.renderOverview({internet_history:{bucket_seconds:10,points:[{ms:50},{ms:50}]}}));
    for (const row of short.slice(8)) assert.equal(row.slice(0,24), ".".repeat(22) + "gg");
    const incompatible = pixels(app.renderOverview({internet_history:{bucket_seconds:5,points:[{ms:50}]}}));
    for (const row of incompatible.slice(8)) assert.equal(row.slice(0,24), ".".repeat(24));
});

test("mini chart recovers its scale immediately when a spike exits the visible window", async () => {
    const app = launch("");
    await app.ready;
    const points = Array.from({length:72}, () => ({ms:20}));
    points[48] = {ms:5000};
    const history = {bucket_seconds:10,points};
    const render = () => pixels(app.renderOverview({internet_history:history}));
    const withSpike = render();
    assertBar(withSpike, 0, 8, "r");
    assertBar(withSpike, 23, 1, "g");
    // Advance one bucket. The spike is still in the twelve-minute history,
    // but no longer visible on overview; the mini chart returns to 50 ms.
    points.shift();
    points.push({ms:20});
    const recovered = render();
    for (let i = 0; i < 24; i++) assertBar(recovered, i, 4, "g");
    const detailed = pixels(app.render({internet_history:history}));
    assertBar(detailed, 47, 8, "r");
    assertBar(detailed, 71, 1, "g");
});

test("loss icons retain status colors, while overview percentages and detailed window labels are white", async () => {
    const app = launch("");
    await app.ready;
    const region = (rows, left, right) => rows.slice(0,7).map(row => row.slice(left,right)).join("");
    for (const [counts, color] of [
        [{probes:100,lost:0}, "g"],
        [{probes:100,lost:1}, "y"],
        [{probes:100,lost:20}, "r"],
        [{probes:100,lost:100}, "r"],
        [null, "r"]
    ]) {
        const network = {internet_loss:{last_minute:counts, window:counts}};
        const overview = pixels(app.renderOverview(network));
        const icon = region(overview,27,30);
        const value = region(overview,31,50);
        assert.ok(icon.includes(color));
        assert.match(value, /w/);
        assert.match(value, /^[.w]+$/);
        const loss = pixels(app.renderLoss(network));
        for (const label of [region(loss,1,11),region(loss,37,51)]) {
            assert.match(label, /w/);
            assert.match(label, /^[.w]+$/);
        }
        assert.ok(region(loss,12,35).includes(color));
        assert.ok(region(loss,52,71).includes(color));
    }
});

test("renders both RTTs with icons, handles failures, recovers and stops polling", async () => {
    const app = launch("http://192.168.1.10:8080/");
    await app.ready;
    await app.input({ key: "start", action: "short" });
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
    const overview = pixels(app.frames.at(-1));
    assert.deepEqual(overview, pixels(app.renderOverview(data, {state:"unconfigured"}, {state:"unconfigured"})));
    await app.input({ key: "start", action: "press" });
    assert.deepEqual(pixels(app.frames.at(-1)), overview);
    await app.input({ key: "start", action: "short" });
    const latencyScreen = pixels(app.frames.at(-1));
    assert.deepEqual(latencyScreen, pixels(app.render(data)));
    await app.input({ key: "start", action: "short" });
    const loss = pixels(app.frames.at(-1));
    assert.deepEqual(loss, pixels(app.renderLoss(data)));
    assert.notDeepEqual(loss, latencyScreen);

    await app.input({ key: "encoder", action: "clockwise", delta: 1 });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "encoder", action: "clockwise", delta: 1 });
    assert.deepEqual(pixels(app.frames.at(-1)), overview);
    await app.input({ key: "encoder", action: "counterclockwise", delta: -1 });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "encoder", action: "counterclockwise", delta: -1 });
    assert.deepEqual(pixels(app.frames.at(-1)), loss);
    await app.input({ key: "ok", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter({state:"unconfigured"})));
    await app.input({ key: "ok", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), overview);
    await app.input({ key: "ok", action: "short" });
    assert.deepEqual(pixels(app.frames.at(-1)), latencyScreen);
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
    await app.input({ key: "start", action: "short" });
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

test("printer state changes update overview without switching the manually selected screen", async () => {
    const app = launch("http://192.168.1.10:8080/");
    app.setPrinter({state:"idle"});
    await app.ready;
    const networkData = {router_ms:0.65,internet_ms:21.3};
    const energy = {state:"unconfigured"};
    const print = {state:"printing",progress:42,remaining_minutes:80,model:"CLIP"};
    const drying = {state:"drying",drying:[{ams_id:"1",remaining_minutes:378,filament:"PETG"}]};
    const states = [
        print, {...print,remaining_minutes:79}, {state:"paused"},
        {state:"finished"}, {state:"idle"}, drying,
        {...drying,drying:[{...drying.drying[0],remaining_minutes:377}]},
        {...drying,error_code:"05004001"}, {...drying,hms_count:1},
        {state:"offline"}, {state:"waiting"}, {state:"stale"},
        new Error("unavailable"), {state:"idle"}
    ];
    for (const printer of states) {
        app.setPrinter(printer);
        await app.poll();
        assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderOverview(
            networkData, printer instanceof Error ? null : printer, energy)));
    }
    await app.input({key:"start",action:"short"}); // latency
    const network = pixels(app.frames.at(-1));
    assert.deepEqual(network, pixels(app.render(networkData)));
    const count = app.frames.length;
    for (const printer of states) {
        app.setPrinter(printer);
        await app.poll();
        assert.deepEqual(pixels(app.frames.at(-1)), network);
    }
    assert.equal(app.frames.length, count);
    await app.input({key:"start",action:"short"}); // loss
    await app.input({key:"start",action:"short"}); // printer
    app.setPrinter(print);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(print)));
    app.setPrinter(drying);
    await app.poll();
    assert.deepEqual(pixels(app.frames.at(-1)), pixels(app.renderPrinter(drying)));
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
    assert.deepEqual(pixels(app.frames.at(-1)),pixels(app.renderOverview(
        {router_ms:0.65,internet_ms:21.3}, {state:"unconfigured"}, {state:"unconfigured"})));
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
    const clockPixels = before.slice(0,7).map(row => row.slice(55)).join("");
    assert.match(clockPixels, /w/);
    assert.match(clockPixels, /^[.w]+$/);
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
