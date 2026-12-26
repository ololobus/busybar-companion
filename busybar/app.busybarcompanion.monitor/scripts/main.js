const APP = "app.busybarcompanion.monitor";
const DEVICE = "http://localhost/api";
const REFRESH_MS = 5000;
const OVERVIEW_SCREEN = 0;
const PRINTER_SCREEN = 3;
const ENERGY_SCREEN = 4;
const ENERGY_BUCKET_SECONDS = 1200;
const WIDTH = 72;
const HEIGHT = 16;
const HISTORY_BUCKET_SECONDS = 10;
const GREEN_MAX_MS = 50;
const YELLOW_MAX_MS = 100;
const MIN_CHART_MAX_MS = 50;
const MAX_DISPLAY_MS = 99900; // 99.9 s is the last representable reading.

// A compact 7-pixel font keeps both readings inside their 36-pixel slots.
const FONT = {
    "0": ["###", "#.#", "#.#", "#.#", "#.#", "#.#", "###"],
    "1": [".#.", "##.", ".#.", ".#.", ".#.", ".#.", "###"],
    "2": ["###", "..#", "..#", "###", "#..", "#..", "###"],
    "3": ["###", "..#", "..#", "###", "..#", "..#", "###"],
    "4": ["#.#", "#.#", "#.#", "###", "..#", "..#", "..#"],
    "5": ["###", "#..", "#..", "###", "..#", "..#", "###"],
    "6": ["###", "#..", "#..", "###", "#.#", "#.#", "###"],
    "7": ["###", "..#", "..#", ".#.", ".#.", ".#.", ".#."],
    "8": ["###", "#.#", "#.#", "###", "#.#", "#.#", "###"],
    "9": ["###", "#.#", "#.#", "###", "..#", "..#", "###"],
    ".": [".", ".", ".", ".", ".", ".", "#"],
    ":": [".", ".", "#", ".", "#", ".", "."],
    "-": ["...", "...", "...", "###", "...", "...", "..."],
    "∞": [".......", ".##.##.", "#..#..#", "#..#..#", "#..#..#", ".##.##.", "......."],
    "m": [".....", ".....", "#####", "#.#.#", "#.#.#", "#.#.#", "#.#.#"],
    "s": ["...", "...", ".##", "#..", ".#.", "..#", "##."],
    "%": ["##..#", "##..#", "...#.", "..#..", ".#...", "#..##", "#..##"]
};

// Three-by-five uppercase letters for short status labels and filenames.
// Expand the vertical strokes to seven pixels to match the network digits.
const LETTERS = {
    A:"010101111101101", B:"110101110101110", C:"011100100100011",
    D:"110101101101110", E:"111100110100111", F:"111100110100100",
    G:"011100101101011", H:"101101111101101", I:"111010010010111",
    J:"001001001101010", K:"101101110101101", L:"100100100100111",
    M:"101111111101101", N:"101111111111101", O:"010101101101010",
    P:"110101110100100", Q:"010101101111011", R:"110101110101101",
    S:"011100010001110", T:"111010010010010", U:"101101101101111",
    V:"101101101101010", W:"101101111111101", X:"101101010101101",
    Y:"101101010010010", Z:"111001010100111",
    "_":"000000000000111", "?":"110001010000010", " ":"000000000000000"
};
Object.keys(LETTERS).forEach(key => {
    const rows = LETTERS[key].match(/.{3}/g).map(row => row.replace(/0/g, ".").replace(/1/g, "#"));
    FONT[key] = [rows[0], rows[1], rows[1], rows[2], rows[3], rows[3], rows[4]];
});
FONT.k = ["#..", "#..", "#.#", "##.", "#.#", "#.#", "#.#"];
FONT.h = ["#..", "#..", "#..", "##.", "#.#", "#.#", "#.#"];
FONT["°"] = [".#.", "#.#", ".#.", "...", "...", "...", "..."];
FONT["!"] = ["#", "#", "#", "#", ".", ".", "#"];
FONT["<"] = ["...", "..#", ".#.", "#..", ".#.", "..#", "..."];

const ROUTER = [
    ".#...#.",
    ".#...#.",
    "#######",
    "#.....#",
    "#.#.#.#",
    "#######"
];

const CLOUD = [
    "...###..",
    "..#...#.",
    ".##...#.",
    "#......#",
    "#......#",
    ".######."
];

const PALETTE = [
    ". c #000000",
    "w c #FFFFFF",
    "b c #54CAFF",
    "g c #3DDC84",
    "y c #FFD43B",
    "r c #FF5151",
    "o c #FF9F43"
];

let timer;
let stopped = false;
let refreshing = false;
let lastFrame = "";
let drawing = false;
let wantedFrame = null;
let configured = false;
let loading = true;
let latestData = {};
let screen = 0;
let printerData = null;
let printerLoading = true;
let printerRefreshing = false;
let printerScroll = 0;
let lastPrinterEvent = null;
let energyEnabled = false;
let energyData = null;
let energyRefreshing = false;
let clock = "--:--";
let clockRefreshing = false;
const SCREENS = [
    () => overviewFrame(latestData, printerData, energyData, clock, loading, printerLoading, energyEnabled),
    () => latencyFrame(latestData, loading),
    () => lossFrame(latestData, loading),
    () => printerFrame(printerData, printerLoading, printerScroll),
    () => energyFrame(energyData, clock)
];

async function json(url) {
    const response = await fetch(url);
    if (!response.ok) throw new Error("HTTP " + response.status);
    return response.json();
}

function isLatency(ms) {
    return typeof ms === "number" && isFinite(ms) && ms >= 0;
}

function formatLatency(ms) {
    if (!isLatency(ms) || ms > MAX_DISPLAY_MS) return "∞";

    // Switch to seconds as soon as the rounded millisecond value reaches 100.
    const tenths = Math.round(ms * 10);
    if (tenths < 1000) return (tenths / 10).toFixed(1) + "ms";

    // At most three significant digits, with insignificant trailing zeros
    // removed: 0.125s, 1.23s, 12.3s, 99.9s. All fit the 26-pixel slot.
    const step = ms < 1000 ? 1 : ms < 10000 ? 10 : 100;
    return String(Math.round(ms / step) * step / 1000) + "s";
}

function canvas() {
    const pixels = [];
    for (let y = 0; y < HEIGHT; y++) pixels.push(new Array(WIDTH).fill("."));
    return pixels;
}

function put(pixels, x, y, color) {
    if (x >= 0 && x < WIDTH && y >= 0 && y < HEIGHT) pixels[y][x] = color;
}

function fillBar(pixels, x, height, color) {
    for (let y = HEIGHT - 1; y > HEIGHT - 1 - height; y--) put(pixels, x, y, color);
}

function stamp(pixels, x, y, rows, color) {
    for (let dy = 0; dy < rows.length; dy++) {
        for (let dx = 0; dx < rows[dy].length; dx++) {
            if (rows[dy][dx] === "#") put(pixels, x + dx, y + dy, color);
        }
    }
}

function text(pixels, x, y, value, color) {
    for (let i = 0; i < value.length; i++) {
        const glyph = FONT[value[i]];
        stamp(pixels, x, y, glyph, color);
        x += glyph[0].length + 1;
    }
}

function reading(pixels, x, ms, loading) {
    const value = loading ? "--ms" : formatLatency(ms);
    text(pixels, x, 0, value, value === "∞" ? "r" : "w");
}

function barColor(ms) {
    if (ms <= GREEN_MAX_MS) return "g";
    if (ms <= YELLOW_MAX_MS) return "y";
    return "r";
}

function chart(pixels, history, width = WIDTH) {
    // Use only the chronological 10-second bins visible on this chart,
    // one pixel per display column (72 on the full screen, 24 on overview).
    // Ignore incompatible bucket durations from older servers.
    const points = history && history.bucket_seconds === HISTORY_BUCKET_SECONDS && Array.isArray(history.points)
        ? history.points.slice(-width) : [];
    let high = MIN_CHART_MAX_MS;
    for (let i = 0; i < points.length; i++) {
        const point = points[i];
        if (point && !point.timeout && isLatency(point.ms) && point.ms <= MAX_DISPLAY_MS) {
            high = Math.max(high, point.ms);
        }
    }

    // Filled bars share a zero baseline and a scale of at least 50 ms.
    // The color thresholds are absolute and independent of the height scale.
    const top = 8;
    const bottom = 15;
    const height = bottom - top + 1;
    // Normalize independently so spikes outside this chart's time window
    // cannot flatten its visible readings.
    const offset = width - points.length;
    for (let i = 0; i < points.length; i++) {
        const point = points[i];
        if (!point || (!point.timeout && !isLatency(point.ms))) continue;

        // A bucket always occupies exactly one pixel, including both edges.
        const x = i + offset;
        const unavailable = point.timeout || point.ms > MAX_DISPLAY_MS;
        const color = unavailable ? "r" : barColor(point.ms);
        const barHeight = unavailable ? height
            : Math.max(1, Math.min(height, Math.ceil(point.ms / high * height)));

        // A timeout (including in a bucket with a successful probe) is a
        // full-height red bar, not a zero-latency value.
        fillBar(pixels, x, barHeight, color);
    }
}

function latencyFrame(data, loading) {
    data = data || {};
    const pixels = canvas();
    stamp(pixels, 1, 1, ROUTER, "b");
    stamp(pixels, 37, 1, CLOUD, "g");
    reading(pixels, 10, data.router_ms, loading);
    reading(pixels, 46, data.internet_ms, loading);
    chart(pixels, data.internet_history);

    return bitmap(pixels);
}

function lossPercent(counts) {
    if (!counts || !Number.isInteger(counts.probes) || !Number.isInteger(counts.lost) ||
        counts.probes <= 0 || counts.lost < 0 || counts.lost > counts.probes) return null;
    return 100 * counts.lost / counts.probes;
}

function formatLoss(counts) {
    const percent = lossPercent(counts);
    if (percent === null) return "--%";
    if (percent === 0 || percent === 100) return String(percent) + "%";
    return (Math.round(percent * 10) / 10).toFixed(1).replace(/^100\.0$/, "100") + "%";
}

function lossColor(percent) {
    if (percent === 0) return "g";
    if (percent < 20) return "y";
    return "r";
}

function lossReading(pixels, x, label, counts, loading) {
    text(pixels, x, 0, label, "w");
    const percent = lossPercent(counts);
    text(pixels, x + (label === "1m" ? 11 : 15), 0, formatLoss(counts),
        percent === null ? (loading ? "w" : "r") : lossColor(percent));
}

function lossChart(pixels, history) {
    const points = history && history.bucket_seconds === HISTORY_BUCKET_SECONDS && Array.isArray(history.points)
        ? history.points.slice(-WIDTH) : [];
    const offset = WIDTH - points.length;
    for (let i = 0; i < points.length; i++) {
        const percent = lossPercent(points[i]);
        if (percent === null) continue;
        // Fixed 0–100% scale across the eight rows. A green baseline pixel
        // distinguishes measured 0% loss from a gap with no measurements.
        const height = Math.max(1, Math.ceil(percent * 8 / 100));
        fillBar(pixels, i + offset, height, lossColor(percent));
    }
}

function lossFrame(data, loading) {
    data = data || {};
    const pixels = canvas();
    const loss = data.internet_loss || {};
    lossReading(pixels, 1, "1m", loss.last_minute, loading);
    lossReading(pixels, 37, "12m", loss.window, loading);
    lossChart(pixels, data.internet_history);
    return bitmap(pixels);
}

function textWidth(value) {
    let width = 0;
    for (let i = 0; i < value.length; i++) width += FONT[value[i]][0].length + 1;
    return Math.max(0, width - 1);
}

function safeLabel(value) {
    return typeof value === "string" ? value.toUpperCase().replace(/[^A-Z0-9 ._%?-]/g, "?") : "";
}

function fitLabel(value, width, offset) {
    if (textWidth(value) <= width) return value;
    // Scroll oversized filenames with a small gap between repetitions.
    const loop = value + "   ";
    const start = (offset || 0) % loop.length;
    value = loop.slice(start) + loop;
    let result = "";
    for (let i = 0; i < value.length; i++) {
        if (textWidth(result + value[i]) > width) break;
        result += value[i];
    }
    return result;
}

function rightText(pixels, right, y, value, color) {
    text(pixels, right - textWidth(value), y, value, color);
}

function remainingTime(minutes) {
    if (!Number.isInteger(minutes) || minutes < 0) return "--";
    if (minutes < 60) return minutes + "m";
    const hours = Math.floor(minutes / 60);
    if (hours >= 100) return hours + "h";
    return hours + "h" + String(minutes % 60).padStart(2, "0") + "m";
}

function amsLabel(id) {
    // Regular AMS IDs are zero-based; match the printer's human-readable A1/A2.
    const n = Number(id);
    return id !== undefined && id !== null && id !== "" &&
        Number.isInteger(n) && n >= 0 && n < 9 ? "A" + (n + 1) : "A?";
}

function amsTemperature(unit) {
    const t = unit && unit.temperature_c;
    return typeof t === "number" && isFinite(t) && t >= -40 && t <= 100
        ? t.toFixed(1) + "°C" : "--°C";
}

function amsHumidity(unit) {
    const rh = unit && unit.humidity_percent;
    if (typeof rh === "number" && isFinite(rh) && rh >= 0 && rh <= 100)
        return Math.round(rh) + "%";
    const level = unit && unit.humidity_level;
    // The five-level Bambu indicator is not an RH measurement.
    return Number.isInteger(level) && level >= 1 && level <= 5 ? "L" + level : "--%";
}

function idleAmsFrame(pixels, units) {
    // Fixed columns for the two 7-pixel-tall rows: status, AMS, °C, % RH.
    // The widest supported temperature and 100% humidity still fit.
    text(pixels, 0, 0, "P2S", "g");
    text(pixels, 0, 8, "IDLE", "g");
    for (let i = 0; i < Math.min(2, units.length); i++) {
        const unit = units[i];
        const y = i * 8;
        text(pixels, 17, y, amsLabel(unit.id), "b");
        rightText(pixels, 52, y, amsTemperature(unit), "w");
        rightText(pixels, WIDTH, y, amsHumidity(unit), "b");
    }
    return bitmap(pixels);
}

// A first live report establishes the baseline. Connection failures and
// stale reports are not printer events, so recovering the same state does
// not steal the display from the manually selected screen.
function printerEventKey(data) {
    if (!data || !["idle", "preparing", "printing", "paused", "finished", "failed", "drying"].includes(data.state))
        return null;
    if (data.error_code) return "error:" + data.error_code;
    let key = data.state;
    if (data.state === "drying" && Array.isArray(data.drying) && data.drying.length) {
        const unit = data.drying[0];
        if (unit && unit.ams_id != null) key += ":" + String(unit.ams_id);
    }
    if (Number.isInteger(data.hms_count) && data.hms_count > 0) {
        const codes = Array.isArray(data.hms_codes) ? data.hms_codes.slice().sort() : [];
        key += ":hms:" + data.hms_count + ":" + codes.join(",");
    }
    return key;
}

function printerFrame(data, loading, offset) {
    const pixels = canvas();
    data = data || {};
    const state = data.state;
    const label = (title, detail, color) => {
        text(pixels, 0, 0, title, color);
        text(pixels, 0, 8, fitLabel(detail, WIDTH, 0), "w");
        return bitmap(pixels);
    };
    if (loading) return label("P2S", "CONNECTING", "b");
    if (state === "unconfigured") return label("P2S SETUP", "SET ON SERVER", "y");
    if (!state) return label("P2S", "SERVER ERROR", "r");
    if (state === "offline") return label("P2S OFFLINE", "NO CONNECTION", "r");
    if (state === "waiting") return label("P2S NO DATA", "WAITING", "y");
    if (state === "stale") return label("P2S STALE", "NO RECENT DATA", "y");

    const printing = state === "printing" || state === "preparing" || state === "paused";
    const error = data.error_code || state === "failed";
    const warning = Number.isInteger(data.hms_count) && data.hms_count > 0;
    if (error) {
        const code = safeLabel(data.error_code);
        return label("P2S ERROR", code ? "E " + code : "PRINT FAILED", "r");
    }
    if (printing) {
        const title = warning ? "WARN" : state === "paused" ? "PAUSE" : state === "preparing" ? "PREP" : "PRINT";
        const color = warning || state === "paused" ? "y" : "b";
        text(pixels, 0, 0, title, color);
        const progress = Number.isInteger(data.progress) && data.progress >= 0 && data.progress <= 100
            ? data.progress : null;
        const percent = progress === null ? "--%" : progress + "%";
        const duration = remainingTime(data.remaining_minutes);
        rightText(pixels, WIDTH, 0, duration, "w");
        // The middle value is right-aligned against the ETA with a two-pixel gap.
        const end = WIDTH - textWidth(duration) - 2;
        if (end - textWidth(percent) > textWidth(title)) rightText(pixels, end, 0, percent, "g");
        const material = fitLabel(safeLabel(data.filament), 25, 0);
        const model = safeLabel(data.model) || "PRINT JOB";
        const modelWidth = WIDTH - (material ? textWidth(material) + 2 : 0);
        text(pixels, 0, 8, fitLabel(model, modelWidth, offset), "w");
        if (material) rightText(pixels, WIDTH, 8, material, "b");
        if (progress !== null) {
            for (let x = 0; x < Math.round(WIDTH * progress / 100); x++) put(pixels, x, 15, "g");
        }
        // Row 15 is reserved for progress; letters end at row 14.
        return bitmap(pixels);
    }
    if (state === "drying" && Array.isArray(data.drying) && data.drying.length) {
        const unit = data.drying[0] || {};
        const title = warning ? "DRY!" : "DRY";
        text(pixels, 0, 0, title + " " + amsLabel(unit.ams_id), "y");
        rightText(pixels, WIDTH, 0, remainingTime(unit.remaining_minutes), "w");
        // Look up the active drying unit by ID, never by its array position.
        const sensors = Array.isArray(data.ams)
            ? data.ams.find(a => a && unit.ams_id != null && a.id != null &&
                String(a.id) === String(unit.ams_id)) : null;
        text(pixels, 0, 8, amsTemperature(sensors), "w");
        rightText(pixels, 45, 8, amsHumidity(sensors), "b");
        const material = fitLabel(safeLabel(unit.filament), 25, 0);
        if (material) rightText(pixels, WIDTH, 8, material, "w");
        return bitmap(pixels);
    }
    if (warning) {
        const code = Array.isArray(data.hms_codes) ? safeLabel(data.hms_codes[0]) : "";
        return label("P2S HMS " + data.hms_count, code || String(data.hms_count) + " ALERTS", "y");
    }
    if (state === "finished") return label("P2S DONE", safeLabel(data.model) || "PRINT COMPLETE", "g");
    if (state === "idle") {
        const units = Array.isArray(data.ams) ? data.ams.filter(a => a && a.id != null) : [];
        if (units.length) return idleAmsFrame(pixels, units);
        return label("P2S IDLE", "ONLINE", "g");
    }
    return label("P2S ONLINE", "UNKNOWN STATE", "y");
}

const BOLT = ["...#.", "..##.", ".##..", "#####", "..##.", ".##..", ".#..."];

// Overview: 24 pixels (four minutes of RTT), 3-pixel gap, 23 pixels
// (loss and power), 3-pixel gap, 19 pixels (clock and printer status).
const OVERVIEW_CHART_WIDTH = 24;
const OVERVIEW_MIDDLE_X = OVERVIEW_CHART_WIDTH + 3;
const OVERVIEW_MIDDLE_END = WIDTH - 19 - 3;
const OVERVIEW_CLOUD = ["..##.", ".#..#", "##..#", "#...#", ".###."];
const OVERVIEW_LOSS = ["###", "#.#", "###", "...", "#.#", ".#.", "#.#"];
const OVERVIEW_BOLT = ["..#", ".##", ".#.", "###", ".#.", "##.", "#.."];

function overviewLatency(ms, loading) {
    if (loading) return "--ms";
    const full = formatLatency(ms);
    if (textWidth(full) <= OVERVIEW_CHART_WIDTH - OVERVIEW_CLOUD[0].length - 1) return full;
    if (ms === 0) return "0ms";
    if (ms < 1) return "<1ms";
    if (ms < 99.5) return Math.round(ms) + "ms";
    // Fit seconds without overflowing the compact reading area.
    return String(Math.round(ms / 10) / 100) + "s";
}

function overviewPower(w) {
    const full = formatPower(w);
    if (textWidth(full) <= 19) return full;
    const tenths = (w / 1000).toFixed(1) + "kW";
    if (textWidth(tenths) <= 19) return tenths;
    const whole = (w / 1000).toFixed(0) + "kW";
    // At the negative end of the range, rounding -99.5kW or lower to
    // -100kW would need an extra digit. Truncate only in that edge case.
    return textWidth(whole) <= 19 ? whole : Math.trunc(w / 1000) + "kW";
}

function overviewPrinter(data, loading) {
    if (loading) return ["--", "b"];
    if (!data) return ["ERROR", "r"];
    if (data.error_code || data.state === "failed") return ["ERROR", "r"];
    if (data.hms_count > 0) return ["WARN", "y"];
    switch (data.state) {
        case "idle": return ["IDLE", "g"];
        case "preparing": return ["PREP", "b"];
        case "printing": return ["PRINT", "b"];
        case "paused": return ["PAUSE", "y"];
        case "finished": return ["DONE", "g"];
        case "drying": return ["DRY", "y"];
        case "offline": return ["OFF", "r"];
        case "waiting": return ["WAIT", "y"];
        case "stale": return ["STALE", "y"];
        case "unconfigured": return ["--", "b"];
        default: return ["?", "y"];
    }
}

function overviewFrame(network, printer, energy, time, loading, printerLoading, energyEnabled) {
    network = network || {};
    const pixels = canvas();
    const cell = (x, right, y, icon, iconColor, value, valueColor) => {
        stamp(pixels, x, y + Math.floor((7 - icon.length) / 2), icon, iconColor);
        rightText(pixels, right, y, value, valueColor);
    };
    const internet = overviewLatency(network.internet_ms, loading);
    const internetColor = loading ? "b" : internet === "∞" ? "r" :
        network.internet_ms <= GREEN_MAX_MS ? "g" :
        network.internet_ms <= YELLOW_MAX_MS ? "o" : "r";
    cell(0, OVERVIEW_CHART_WIDTH, 0, OVERVIEW_CLOUD, internetColor, internet, internet === "∞" ? "r" : "w");
    chart(pixels, network.internet_history, OVERVIEW_CHART_WIDTH);

    const counts = network.internet_loss && network.internet_loss.window;
    const percent = lossPercent(counts);
    const loss = formatLoss(counts);
    const lossTone = percent === null ? (loading ? "b" : "r") : lossColor(percent);
    cell(OVERVIEW_MIDDLE_X, OVERVIEW_MIDDLE_END, 0, OVERVIEW_LOSS, lossTone, loss, "w");

    const power = overviewPower(energy && energy.state === "online" ? energy.power_w : null);
    const powerTone = power !== "--W" ? "y" :
        !energyEnabled && (!energy || energy.state === "unconfigured") ? "b" : "r";
    cell(OVERVIEW_MIDDLE_X, OVERVIEW_MIDDLE_END, 8, OVERVIEW_BOLT, powerTone, power, power === "--W" ? powerTone : "w");
    rightText(pixels, WIDTH, 0, time || "--:--", "w");
    const status = overviewPrinter(printer, printerLoading);
    rightText(pixels, WIDTH, 8, status[0], status[1]);
    return bitmap(pixels);
}

function formatPower(w) {
    if (typeof w !== "number" || !isFinite(w)) return "--W";
    if (Math.abs(w) < 999.5) return Math.round(w) + "W";
    if (Math.abs(w) < 100000) return (w / 1000).toFixed(Math.abs(w) < 10000 ? 2 : 1) + "kW";
    return "--W";
}

function formatClock(data) {
    // The device API supplies ISO 8601 with its configured timezone offset.
    // Preserve the local wall-clock fields rather than converting to UTC in JS.
    const timestamp = data && data.timestamp;
    const match = typeof timestamp === "string" &&
        /^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):([0-5]\d):[0-5]\d(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.exec(timestamp);
    return match ? match[1] + ":" + match[2] : "--:--";
}

function energyFrame(data, time) {
    data = data || {};
    const pixels = canvas();
    const online = data.state === "online";
    stamp(pixels, 0, 0, BOLT, online ? "y" : "r");
    const power = formatPower(online ? data.power_w : null);
    text(pixels, 7, 0, power, power === "--W" ? "r" : "w");
    rightText(pixels, WIDTH, 0, time || "--:--", "w");

    // One 20-minute average grid-import power per column. Blue has no
    // alarm implication; the common zero-based scale adapts to demand.
    const history = data.history;
    const points = history && history.bucket_seconds === ENERGY_BUCKET_SECONDS && Array.isArray(history.points)
        ? history.points.slice(-WIDTH) : [];
    const valid = w => typeof w === "number" && isFinite(w) && w >= 0;
    let high = 500;
    for (const w of points) if (valid(w)) high = Math.max(high, w);
    const offset = WIDTH - points.length;
    for (let i = 0; i < points.length; i++) {
        const w = points[i];
        if (!valid(w)) continue;
        const height = Math.max(1, Math.min(8, Math.ceil(w / high * 8)));
        fillBar(pixels, offset + i, height, "b");
    }
    return bitmap(pixels);
}

function bitmap(pixels) {
    // One XPM2 element replaces the entire previous frame atomically.
    const rows = pixels.map(row => row.join(""));
    const xpm = ["! XPM2", WIDTH + " " + HEIGHT + " " + PALETTE.length + " 1"]
        .concat(PALETTE, rows).join("\n");
    return [{ id: "latency", type: "xpmbitmap", x: 0, y: 0, align: "top_left", data: xpm }];
}

function setupFrame() {
    return ["Set server URL", "in app Setup"].map((value, i) => ({
        id: "setup" + i,
        type: "text",
        x: 36,
        y: i === 0 ? 4 : 12,
        align: "center",
        font: "small",
        text: value,
        color: "#FFFFFFFF"
    }));
}

async function draw(elements) {
    // Serialize writes. If the wheel is turned during a display request,
    // use the newest desired frame next instead of racing two draws.
    wantedFrame = elements;
    if (stopped || drawing) return;
    drawing = true;
    try {
        while (!stopped && wantedFrame) {
            const elements = wantedFrame;
            wantedFrame = null;
            const frame = JSON.stringify(elements);
            if (frame === lastFrame) continue;

            const response = await fetch(DEVICE + "/display/draw", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ application_name: APP, priority: 50, elements: elements })
            });
            if (!response.ok) throw new Error("Draw HTTP " + response.status);
            lastFrame = frame;
        }
    } finally {
        drawing = false;
    }
}

function redraw() {
    return draw(SCREENS[screen]());
}

async function refreshNetwork(baseURL) {
    if (stopped || refreshing) return;
    refreshing = true;
    let data = {};
    try {
        data = await json(baseURL + "/api/v1/latency");
    } catch (error) {
        console.error("Latency request failed");
    }

    try {
        latestData = data;
        loading = false;
        if (screen < PRINTER_SCREEN && !stopped) await redraw();
    } catch (error) {
        console.error("Display: " + error);
    } finally {
        refreshing = false;
    }
}

async function refreshPrinter(baseURL) {
    if (stopped || printerRefreshing) return;
    printerRefreshing = true;
    try {
        const data = await json(baseURL + "/api/v1/printer");
        if (printerData && data && data.model === printerData.model && data.state === printerData.state) {
            if (screen === PRINTER_SCREEN) printerScroll += 3;
        } else {
            printerScroll = 0;
        }
        const event = printerEventKey(data);
        if (event !== null) {
            if (lastPrinterEvent !== null && event !== lastPrinterEvent && !stopped) {
                screen = PRINTER_SCREEN;
                printerScroll = 0;
            }
            lastPrinterEvent = event;
        }
        printerData = data;
    } catch (error) {
        printerData = null;
        printerScroll = 0;
        console.error("Printer request failed");
    }
    printerLoading = false;
    try {
        if ((screen === OVERVIEW_SCREEN || screen === PRINTER_SCREEN) && !stopped) await redraw();
    } catch (error) {
        console.error("Display: " + error);
    } finally {
        printerRefreshing = false;
    }
}

async function refreshEnergy(baseURL) {
    if (stopped || energyRefreshing) return;
    energyRefreshing = true;
    try {
        const data = await json(baseURL + "/api/v1/electricity");
        energyData = data;
        energyEnabled = !!(data && data.configured);
        if (!energyEnabled && screen === ENERGY_SCREEN) {
            screen = 0;
            if (!stopped) await redraw().catch(() => console.error("Display update failed"));
        }
    } catch (error) {
        energyData = null;
        // An older backend has no electricity endpoint. Keep its four
        // screens; after discovery, a temporary error keeps the energy screen.
    }
    try {
        if ((screen === OVERVIEW_SCREEN || screen === ENERGY_SCREEN) && !stopped) await redraw();
    } catch (error) {
        console.error("Display: " + error);
    } finally {
        energyRefreshing = false;
    }
}

async function refreshClock() {
    if (stopped || clockRefreshing) return;
    clockRefreshing = true;
    try {
        clock = formatClock(await json(DEVICE + "/time"));
    } catch (error) {
        clock = "--:--";
    }
    try {
        if ((screen === OVERVIEW_SCREEN || screen === ENERGY_SCREEN) && !stopped) await redraw();
    } catch (error) {
        console.error("Display: " + error);
    } finally {
        clockRefreshing = false;
    }
}

async function refresh(baseURL) {
    // The telemetry endpoints are independent: a failing printer request
    // must not delay the network display (and vice versa).
    await Promise.all([refreshNetwork(baseURL), refreshPrinter(baseURL), refreshEnergy(baseURL), refreshClock()]);
}

const unbind = listen("input", (event) => {
    if (event.key === "back" && event.action === "short") {
        stopped = true;
        if (timer !== undefined) clearInterval(timer);
        setTimeout(unbind, 0);
        return;
    }
    if (!configured || stopped) return;

    let step = 0;
    if ((event.key === "start" || event.key === "ok") && event.action === "short") {
        step = 1;
    } else if (event.key === "encoder") {
        if (event.action === "clockwise") step = 1;
        if (event.action === "counterclockwise") step = -1;
    }
    if (!step) return;
    const count = energyEnabled ? SCREENS.length : ENERGY_SCREEN;
    screen = (screen + step + count) % count;
    return redraw().catch(error => console.error("Display: " + error));
});

function serverURL(settings) {
    const value = settings && settings.values && settings.values.server_url;
    if (typeof value !== "string") return "";
    const url = value.trim().replace(/\/+$/, "");
    // Accept a hostname, IPv4 or bracketed IPv6 address and optional port.
    // Reject embedded credentials, query strings, paths and fragments.
    const match = /^https?:\/\/(?:[A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::([0-9]{1,5}))?$/.exec(url);
    return match && (!match[1] || (+match[1] > 0 && +match[1] <= 65535)) ? url : "";
}

async function main() {
    const baseURL = serverURL(await json(DEVICE + "/apps/settings?app_id=" + APP));

    if (stopped) return;
    if (!baseURL) {
        await draw(setupFrame());
        return;
    }

    configured = true;
    await redraw();
    if (stopped) return;

    timer = setInterval(() => refresh(baseURL), REFRESH_MS);
    await refresh(baseURL);
}

main().catch(() => console.error("Companion startup failed"));
