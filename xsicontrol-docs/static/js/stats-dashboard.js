(function () {
  "use strict";

  const dashboard = document.getElementById("stats-dashboard");
  if (!dashboard || dashboard.dataset.ready === "true") {
    return;
  }
  dashboard.dataset.ready = "true";

  const isEnglish = dashboard.dataset.lang === "en";
  const locale = isEnglish ? "en-US" : "zh-CN";
  const copy = isEnglish
    ? {
        loading: "Loading network statistics…",
        error: "Network statistics could not be loaded.",
        timeout: "The request timed out. Please try again.",
        empty: "No network statistics are available yet.",
        coverage: function (percent) {
          return percent + " of cumulative visits";
        },
        otherPages: "Other pages",
        otherReferers: "Other sources",
        direct: "Direct",
        unknown: "Unknown",
        soFar: "so far",
        atLeastPages: function (value) {
          return "At least " + value + " pages";
        },
        atLeastReferers: function (value) {
          return "At least " + value + " sources";
        },
        visits: function (value) {
          return value + (value === "1" ? " visit" : " visits");
        },
        rank: function (value) {
          return "Rank " + value;
        },
        timezone: function (value) {
          return "Daily visits · " + value;
        },
        trendDescription: function (start, end, total, peak) {
          return (
            start +
            " to " +
            end +
            ", " +
            total +
            " visits in total, with a daily peak of " +
            peak +
            "."
          );
        },
      }
    : {
        loading: "正在加载网络统计…",
        error: "网络统计加载失败，请稍后重试",
        timeout: "请求超时，请重试",
        empty: "暂时没有网络统计数据",
        coverage: function (percent) {
          return "占累计访问 " + percent;
        },
        otherPages: "其余页面",
        otherReferers: "其他来源",
        direct: "直接访问",
        unknown: "未知来源",
        soFar: "进行中",
        atLeastPages: function (value) {
          return "至少 " + value + " 个页面";
        },
        atLeastReferers: function (value) {
          return "至少 " + value + " 个来源";
        },
        visits: function (value) {
          return value + " 次访问";
        },
        rank: function (value) {
          return "第 " + value + " 名";
        },
        timezone: function (value) {
          return "每日访问量 · " + value;
        },
        trendDescription: function (start, end, total, peak) {
          return (
            start +
            "至" +
            end +
            "，累计 " +
            total +
            " 次访问，单日最高 " +
            peak +
            " 次。"
          );
        },
      };

  const numberFormatter = new Intl.NumberFormat(locale);
  const percentFormatter = new Intl.NumberFormat(locale, {
    maximumFractionDigits: 1,
    minimumFractionDigits: 0,
  });
  const compactFormatter = new Intl.NumberFormat(locale, {
    notation: "compact",
    maximumFractionDigits: 1,
  });
  const dateFormatter = new Intl.DateTimeFormat(locale, {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
  const longDateFormatter = new Intl.DateTimeFormat(locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
  const networkHosts = [
    "xairouter.com",
    "xsicontrol.com",
    "yairouter.com",
    "xsirouter.com",
  ];
  const requestTimeout = 8000;
  let activeController = null;
  let requestSequence = 0;

  const byId = function (id) {
    return document.getElementById(id);
  };

  const safeCount = function (value) {
    return Number.isSafeInteger(value) && value >= 0 ? value : 0;
  };

  const formatNumber = function (value) {
    return numberFormatter.format(safeCount(value));
  };

  const formatPercent = function (value) {
    const bounded = Math.min(100, Math.max(0, Number(value) || 0));
    return percentFormatter.format(bounded) + "%";
  };

  const parseDate = function (value) {
    const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value || "");
    if (!match) {
      return null;
    }
    const date = new Date(
      Date.UTC(Number(match[1]), Number(match[2]) - 1, Number(match[3]), 12),
    );
    return Number.isNaN(date.getTime()) ? null : date;
  };

  const showState = function (kind, message) {
    const state = byId("stats-state");
    byId("stats-state-message").textContent = message;
    byId("stats-retry").hidden = kind !== "error";
    state.dataset.state = kind;
    state.setAttribute("role", kind === "error" ? "alert" : "status");
    state.hidden = false;
  };

  const setMetric = function (id, value, overflowLabel) {
    const element = byId(id);
    const formatted = formatNumber(value);
    const overflowed = typeof overflowLabel === "function" && safeCount(value) > 0;
    element.textContent = formatted + (overflowed ? "+" : "");
    if (overflowed) {
      const label = overflowLabel(formatted);
      element.setAttribute("aria-label", label);
      element.title = label;
    } else {
      element.removeAttribute("aria-label");
      element.removeAttribute("title");
    }
  };

  const setSummary = function (stats) {
    setMetric("stats-total-visits", stats.total_visits);
    setMetric(
      "stats-total-pages",
      stats.total_pages,
      stats.pages_overflowed === true ? copy.atLeastPages : null,
    );
    setMetric(
      "stats-total-referers",
      stats.total_referers,
      stats.referers_overflowed === true ? copy.atLeastReferers : null,
    );
  };

  const normalizeItems = function (items, key) {
    if (!Array.isArray(items)) {
      return [];
    }
    return items
      .filter(function (item) {
        return (
          item &&
          typeof item[key] === "string" &&
          item[key].trim() &&
          item[key].trim().toLowerCase() !== "other" &&
          Number.isSafeInteger(item.visits) &&
          item.visits > 0
        );
      })
      .slice(0, 10)
      .map(function (item) {
        return { label: item[key].trim(), visits: item.visits };
      });
  };

  const pageUrl = function (value) {
    try {
      const url = new URL(value);
      return url.protocol === "http:" || url.protocol === "https:" ? url : null;
    } catch (_error) {
      return null;
    }
  };

  const isNetworkHost = function (hostname) {
    const host = hostname.toLowerCase();
    return networkHosts.some(function (root) {
      return host === root || host.endsWith("." + root);
    });
  };

  const refererLabel = function (value) {
    const normalized = value.toLowerCase();
    if (normalized === "direct") {
      return copy.direct;
    }
    if (normalized === "unknown") {
      return copy.unknown;
    }
    return value;
  };

  const createName = function (item, type) {
    const url = type === "pages" ? pageUrl(item.label) : null;
    const linked = url && isNetworkHost(url.hostname);
    const name = document.createElement(linked ? "a" : "span");
    name.className = "stats-ranking-name";
    name.textContent = url
      ? url.hostname + (url.pathname === "/" ? "" : url.pathname)
      : type === "referers"
        ? refererLabel(item.label)
        : item.label;
    name.title = item.label;
    if (linked) {
      name.href = url.href;
      name.setAttribute("aria-label", item.label);
    }
    return name;
  };

  const createRankingItem = function (item, index, totalVisits, peakVisits, type) {
    const share = totalVisits > 0 ? (item.visits / totalVisits) * 100 : 0;
    const row = document.createElement("li");
    row.className = "stats-ranking-item";
    row.style.setProperty("--i", String(index));

    const rank = document.createElement("span");
    rank.className = "stats-ranking-number";
    const visibleRank = document.createElement("span");
    visibleRank.setAttribute("aria-hidden", "true");
    visibleRank.textContent = String(index + 1).padStart(2, "0");
    const accessibleRank = document.createElement("span");
    accessibleRank.className = "visually-hidden";
    accessibleRank.textContent = copy.rank(index + 1);
    rank.append(visibleRank, accessibleRank);

    const main = document.createElement("div");
    main.className = "stats-ranking-main";
    main.appendChild(createName(item, type));

    const track = document.createElement("span");
    track.className = "stats-ranking-track";
    track.setAttribute("aria-hidden", "true");
    const fill = document.createElement("span");
    fill.className = "stats-ranking-fill";
    // The bar compares the entries with each other; the figure beside it is
    // the share of all visits.
    fill.style.width =
      (peakVisits > 0 ? Math.min(100, (item.visits / peakVisits) * 100) : 0) + "%";
    track.appendChild(fill);
    main.appendChild(track);

    const value = document.createElement("span");
    value.className = "stats-ranking-value";
    const formattedVisits = formatNumber(item.visits);
    value.textContent = formattedVisits;
    value.setAttribute("aria-label", copy.visits(formattedVisits));

    const percent = document.createElement("span");
    percent.className = "stats-ranking-percent";
    percent.textContent = formatPercent(share);

    row.append(rank, main, value, percent);
    return row;
  };

  const renderRest = function (element, label, rest, totalVisits) {
    if (rest <= 0 || totalVisits <= 0) {
      element.hidden = true;
      element.replaceChildren();
      return;
    }

    const name = document.createElement("span");
    name.textContent = label;
    const value = document.createElement("strong");
    value.textContent = formatNumber(rest);
    value.setAttribute("aria-label", copy.visits(formatNumber(rest)));
    const percent = document.createElement("span");
    percent.textContent = formatPercent((rest / totalVisits) * 100);
    element.replaceChildren(name, value, percent);
    element.hidden = false;
  };

  const renderRanking = function (options) {
    const list = byId("stats-" + options.type + "-list");
    const empty = byId("stats-" + options.type + "-empty");
    const coverage = byId("stats-" + options.type + "-coverage");
    const rest = byId("stats-" + options.type + "-rest");
    const items = normalizeItems(options.items, options.key);
    const displayedVisits = items.reduce(function (sum, item) {
      return sum + item.visits;
    }, 0);
    const denominator = Math.max(options.totalVisits, displayedVisits);
    const covered = denominator > 0 ? (displayedVisits / denominator) * 100 : 0;
    const peakVisits = items.reduce(function (peak, item) {
      return Math.max(peak, item.visits);
    }, 0);

    list.replaceChildren(
      ...items.map(function (item, index) {
        return createRankingItem(item, index, denominator, peakVisits, options.type);
      }),
    );
    list.hidden = items.length === 0;
    empty.hidden = items.length !== 0;
    coverage.textContent = items.length
      ? copy.coverage(formatPercent(covered))
      : "";
    renderRest(
      rest,
      options.restLabel,
      Math.max(0, denominator - displayedVisits),
      denominator,
    );
  };

  const normalizeTrend = function (stats) {
    const trend = stats && stats.trend;
    if (!trend || !Array.isArray(trend.days) || trend.days.length !== 30) {
      return null;
    }

    const days = trend.days.map(function (item) {
      if (
        !item ||
        typeof item.date !== "string" ||
        !parseDate(item.date) ||
        !Number.isSafeInteger(item.visits) ||
        item.visits < 0
      ) {
        return null;
      }
      return { date: item.date, visits: item.visits };
    });
    if (days.some(function (item) { return item === null; })) {
      return null;
    }

    return {
      timezone:
        typeof trend.timezone === "string" && trend.timezone
          ? trend.timezone
          : "Asia/Shanghai",
      today: safeCount(trend.today),
      last7: safeCount(trend.last_7_days),
      last30: safeCount(trend.last_30_days),
      days: days,
    };
  };

  const renderTrendTable = function (days) {
    const rows = days.map(function (item) {
      const row = document.createElement("tr");
      const date = document.createElement("th");
      date.scope = "row";
      date.textContent = item.date;
      const visits = document.createElement("td");
      visits.textContent = formatNumber(item.visits);
      row.append(date, visits);
      return row;
    });
    byId("stats-trend-table").replaceChildren(...rows);
  };

  const coordinate = function (value) {
    return value.toFixed(2);
  };

  // Today's date in the timezone the statistics are kept in. Swedish dates are
  // written YYYY-MM-DD, like the ones in the statistics.
  const todayIn = function (timeZone) {
    try {
      return new Date().toLocaleDateString("sv-SE", { timeZone: timeZone });
    } catch (_error) {
      return "";
    }
  };

  // A round top for the value axis and the step between its gridlines: at most
  // three steps of 1, 2, 2.5 or 5 times a power of ten, never a fraction of a
  // visit.
  const trendScale = function (peak) {
    const rough = Math.max(1, peak) / 3;
    const magnitude = Math.pow(10, Math.floor(Math.log10(rough)));
    const step = [1, 2, 2.5, 5, 10]
      .map(function (factor) {
        return factor * magnitude;
      })
      .find(function (candidate) {
        return candidate >= rough && Number.isInteger(candidate);
      });
    return { step: step, top: Math.max(step, Math.ceil(peak / step) * step) };
  };

  // The trend as one cubic segment per day. Tangents follow Steffen's monotone
  // method, so the curve is smooth yet never rises above a peak or dips below
  // a trough that the data does not have.
  const trendSegments = function (points) {
    const last = points.length - 1;
    const secant = function (index) {
      return (
        (points[index + 1].y - points[index].y) /
        (points[index + 1].x - points[index].x)
      );
    };
    const tangents = points.map(function (_point, index) {
      if (index === 0 || index === last) {
        return 0;
      }
      const before = secant(index - 1);
      const after = secant(index);
      return (
        (Math.sign(before) + Math.sign(after)) *
        Math.min(Math.abs(before), Math.abs(after), Math.abs(before + after) / 4)
      );
    });
    tangents[0] = (3 * secant(0) - tangents[1]) / 2;
    tangents[last] = (3 * secant(last - 1) - tangents[last - 1]) / 2;

    return points.slice(1).map(function (point, index) {
      const from = points[index];
      const third = (point.x - from.x) / 3;
      return (
        "C" +
        coordinate(from.x + third) +
        "," +
        coordinate(from.y + third * tangents[index]) +
        " " +
        coordinate(point.x - third) +
        "," +
        coordinate(point.y - third * tangents[index + 1]) +
        " " +
        coordinate(point.x) +
        "," +
        coordinate(point.y)
      );
    });
  };

  // The days as plotted, in percent of the plot, and the one being read.
  let trendPoints = [];
  let trendIndex = -1;

  const hideTrendPoint = function () {
    trendIndex = -1;
    byId("stats-trend-cursor").hidden = true;
  };

  const showTrendPoint = function (index, announce) {
    const point = trendPoints[index];
    if (!point) {
      return;
    }
    trendIndex = index;
    const cursor = byId("stats-trend-cursor");
    cursor.style.setProperty("--x", coordinate(point.x) + "%");
    cursor.style.setProperty("--y", coordinate(point.y) + "%");
    cursor.dataset.side = point.x > 60 ? "left" : "right";
    byId("stats-trend-tip-value").textContent = formatNumber(point.visits);
    byId("stats-trend-tip-date").textContent = point.label;
    cursor.hidden = false;
    if (announce) {
      byId("stats-trend-live").textContent =
        point.label + ": " + copy.visits(formatNumber(point.visits));
    }
  };

  // The pointer only has to be nearest to a day, and the arrow keys read the
  // same values.
  const bindTrendCursor = function () {
    const plot = byId("stats-trend-plot");
    const follow = function (event) {
      const last = trendPoints.length - 1;
      const box = plot.getBoundingClientRect();
      if (last < 0 || box.width <= 0) {
        return;
      }
      const ratio = (event.clientX - box.left) / box.width;
      showTrendPoint(Math.min(last, Math.max(0, Math.round(ratio * last))), false);
    };
    plot.addEventListener("pointermove", follow);
    plot.addEventListener("pointerdown", follow);
    plot.addEventListener("pointerleave", function (event) {
      // A finger lifts where it read the value; only a mouse really leaves.
      if (event.pointerType === "mouse") {
        hideTrendPoint();
      }
    });
    plot.addEventListener("focus", function () {
      if (trendIndex < 0) {
        showTrendPoint(trendPoints.length - 1, true);
      }
    });
    plot.addEventListener("blur", hideTrendPoint);
    plot.addEventListener("keydown", function (event) {
      const last = trendPoints.length - 1;
      if (event.key === "Escape") {
        hideTrendPoint();
        return;
      }
      // With nothing read yet, either arrow starts at the latest day.
      const target = {
        ArrowLeft: trendIndex < 0 ? last : trendIndex - 1,
        ArrowRight: trendIndex < 0 ? last : trendIndex + 1,
        Home: 0,
        End: last,
      }[event.key];
      if (target === undefined || last < 0) {
        return;
      }
      event.preventDefault();
      showTrendPoint(Math.min(last, Math.max(0, target)), true);
    });
    document.addEventListener("pointerdown", function (event) {
      if (!plot.contains(event.target)) {
        hideTrendPoint();
      }
    });
  };

  const renderTrend = function (stats) {
    const trend = normalizeTrend(stats);
    const chart = byId("stats-trend-chart");
    const empty = byId("stats-trend-empty");
    hideTrendPoint();
    trendPoints = [];
    if (!trend) {
      chart.hidden = true;
      empty.hidden = false;
      return false;
    }

    byId("stats-trend-today").textContent = formatNumber(trend.today);
    byId("stats-trend-seven").textContent = formatNumber(trend.last7);
    byId("stats-trend-thirty").textContent = formatNumber(trend.last30);
    byId("stats-trend-timezone").textContent = copy.timezone(trend.timezone);
    const peak = Math.max.apply(
      null,
      trend.days.map(function (item) {
        return item.visits;
      }),
    );
    if (peak <= 0) {
      chart.hidden = true;
      empty.hidden = false;
      return false;
    }

    const scale = trendScale(peak);
    const last = trend.days.length - 1;
    // The last day is still running when it is today where the statistics are kept.
    const open = trend.days[last].date === todayIn(trend.timezone);
    trendPoints = trend.days.map(function (item, index) {
      return {
        x: (index / last) * 100,
        y: 100 - (item.visits / scale.top) * 100,
        visits: item.visits,
        label:
          dateFormatter.format(parseDate(item.date)) +
          (open && index === last ? " · " + copy.soFar : ""),
      };
    });

    const at = function (point) {
      return coordinate(point.x) + "," + coordinate(point.y);
    };
    const segments = trendSegments(trendPoints);
    byId("stats-trend-area").setAttribute(
      "d",
      "M0,100 L" + at(trendPoints[0]) + " " + segments.join(" ") + " L100,100 Z",
    );
    byId("stats-trend-line").setAttribute(
      "d",
      "M" + at(trendPoints[0]) + " " + segments.slice(0, open ? last - 1 : last).join(" "),
    );
    // A day that is not over is drawn dashed: its count will still grow.
    byId("stats-trend-open").setAttribute(
      "d",
      open ? "M" + at(trendPoints[last - 1]) + " " + segments[last - 1] : "",
    );
    const end = byId("stats-trend-end");
    end.style.left = coordinate(trendPoints[last].x) + "%";
    end.style.top = coordinate(trendPoints[last].y) + "%";

    const tickFormatter = scale.top >= 100000 ? compactFormatter : numberFormatter;
    const ticks = [];
    const lines = [];
    for (let value = 0; value <= scale.top; value += scale.step) {
      const tick = document.createElement("span");
      tick.textContent = tickFormatter.format(value);
      ticks.push(tick);
      lines.push(document.createElement("i"));
    }
    byId("stats-trend-scale").replaceChildren(...ticks);
    byId("stats-trend-grid").replaceChildren(...lines);

    // A date under every seventh day, counted back from the latest.
    const dates = [];
    for (let index = last; index >= 0; index -= 7) {
      const date = document.createElement("span");
      date.textContent = dateFormatter.format(parseDate(trend.days[index].date));
      date.style.left = coordinate(trendPoints[index].x) + "%";
      if (index === last) {
        date.dataset.edge = "end";
      }
      dates.unshift(date);
    }
    byId("stats-trend-axis").replaceChildren(...dates);

    byId("stats-trend-description").textContent = copy.trendDescription(
      longDateFormatter.format(parseDate(trend.days[0].date)),
      longDateFormatter.format(parseDate(trend.days[last].date)),
      formatNumber(trend.last30),
      formatNumber(peak),
    );
    renderTrendTable(trend.days);
    chart.hidden = false;
    empty.hidden = true;
    return true;
  };

  // Start the entrance over: the line draws itself and the bars grow each time
  // statistics are shown, once the page is actually in view.
  const play = function () {
    const start = function () {
      dashboard.classList.remove("is-ready");
      void dashboard.offsetWidth;
      dashboard.classList.add("is-ready");
    };
    if (!document.hidden) {
      start();
      return;
    }
    document.addEventListener("visibilitychange", function onVisible() {
      if (!document.hidden) {
        document.removeEventListener("visibilitychange", onVisible);
        start();
      }
    });
  };

  const render = function (stats) {
    if (!stats || typeof stats !== "object") {
      throw new Error("Invalid statistics payload");
    }

    const totalVisits = safeCount(stats.total_visits);
    const topUrls = Array.isArray(stats.top_urls) ? stats.top_urls : [];
    const topReferers = Array.isArray(stats.top_referers)
      ? stats.top_referers
      : [];
    setSummary(stats);
    const hasTrendVisits = renderTrend(stats);
    renderRanking({
      type: "pages",
      items: topUrls,
      key: "url",
      totalVisits: totalVisits,
      restLabel: copy.otherPages,
    });
    renderRanking({
      type: "referers",
      items: topReferers,
      key: "referer",
      totalVisits: totalVisits,
      restLabel: copy.otherReferers,
    });

    const hasData =
      totalVisits > 0 ||
      hasTrendVisits ||
      normalizeItems(topUrls, "url").length > 0 ||
      normalizeItems(topReferers, "referer").length > 0;
    if (!hasData) {
      byId("stats-content").hidden = true;
      showState("empty", copy.empty);
      return;
    }

    byId("stats-state").hidden = true;
    byId("stats-content").hidden = false;
    play();
  };

  const load = async function () {
    const sequence = ++requestSequence;
    if (activeController) {
      activeController.abort();
    }
    const controller = new AbortController();
    activeController = controller;
    let timedOut = false;
    const timer = window.setTimeout(function () {
      timedOut = true;
      controller.abort();
    }, requestTimeout);

    dashboard.setAttribute("aria-busy", "true");
    byId("stats-content").hidden = false;
    showState("loading", copy.loading);

    try {
      const response = await fetch(dashboard.dataset.api, {
        credentials: "omit",
        referrerPolicy: "no-referrer",
        signal: controller.signal,
      });
      if (!response.ok) {
        throw new Error("HTTP " + response.status);
      }
      const payload = await response.json();
      if (sequence !== requestSequence) {
        return;
      }
      render(payload && payload.stats);
    } catch (error) {
      if (sequence !== requestSequence) {
        return;
      }
      byId("stats-content").hidden = true;
      showState("error", timedOut ? copy.timeout : copy.error);
    } finally {
      window.clearTimeout(timer);
      if (sequence === requestSequence) {
        activeController = null;
        dashboard.setAttribute("aria-busy", "false");
      }
    }
  };

  byId("stats-retry").addEventListener("click", load);
  bindTrendCursor();
  load();
})();
