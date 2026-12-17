/**
 * 洞察子账户图表增强模块
 * 保持简洁优雅，复用现有样式和组件
 */

class InsightCharts {
  constructor() {
    this.charts = {
      costTrend: null,
      modelDistribution: null,
      modelRequestDistribution: null,
      dailyTrend: null
    };

    // 统一的颜色方案：主色跟随品牌色（--primary-color），与现有系统保持一致
    const brandPrimary =
      (getComputedStyle(document.documentElement).getPropertyValue('--primary-color') || '')
        .trim() || '#6366f1';

    this.colors = {
      primary: brandPrimary,
      success: '#10b981',
      cyan: '#0891b2',
      warning: '#f59e0b',
      danger: '#ef4444',
      purple: '#8b5cf6',
      pink: '#ec4899',
      gray: '#6b7280'
    };

    // 分类色板只在 style.css 里定义一次（--chart-1 … --chart-8），与用量统计页共用
    const rootStyle = getComputedStyle(document.documentElement);
    this.chartColors = Array.from({ length: 8 }, (_, slot) =>
      rootStyle.getPropertyValue(`--chart-${slot + 1}`).trim()
    ).filter(Boolean);
    this.overflowColor = rootStyle.getPropertyValue('--chart-other').trim() || '#94a3b8';

    this.dailyTrendMetric = 'cost';
    this.dailyTrendData = null;
    this.dailyTrendControlsHandler = null;
    this.locale =
      document.documentElement && document.documentElement.lang === 'en'
        ? 'en'
        : 'zh';
  }

  // 金额前缀跟随控制台：币种规则在 script.js 的 prefixCurrency 里，各部署不同
  currency(value) {
    const manager = window.xaiManager;
    return manager && typeof manager.prefixCurrency === 'function'
      ? manager.prefixCurrency(value)
      : `¥${value}`;
  }

  t(key) {
    const dict = {
      zh: {
        dailyCost: '每日花费',
        movingAverage7d: '7日均值',
        cost: '花费',
        requests: '请求数',
        tokens: 'Tokens',
        images: '图片数',
        searches: '搜索次数',
        share: '占比'
      },
      en: {
        dailyCost: 'Daily Cost',
        movingAverage7d: '7-Day Avg',
        cost: 'Cost',
        requests: 'Requests',
        tokens: 'Tokens',
        images: 'Images',
        searches: 'Searches',
        share: 'Share'
      }
    };

    return dict[this.locale]?.[key] || dict.zh[key] || key;
  }

  /**
   * 初始化所有图表
   */
  initCharts(billingData) {
    this.destroyCharts(); // 清理旧图表

    if (!billingData) return;

    // 初始化各个图表
    this.initCostTrendChart(billingData.daily_costs);
    this.initModelDistributionChart(billingData.usage_summary);
    this.initModelRequestDistributionChart(billingData.usage_summary);
    this.initDailyTrendChart(billingData.daily_costs);
  }

  /**
   * 1. 成本趋势图 - 显示每日成本变化
   */
  initCostTrendChart(dailyCosts) {
    const ctx = document.getElementById('costTrendChart');
    if (!ctx || !dailyCosts || dailyCosts.length === 0) return;
    const container = ctx.closest('.chart-container');
    if (container && container.classList.contains('hidden')) return;

    // 按日期排序
    const sortedData = [...dailyCosts].sort((a, b) =>
      new Date(a.date) - new Date(b.date)
    );

    // 准备数据
    const labels = sortedData.map(d => {
      const date = new Date(d.date);
      return `${date.getMonth() + 1}/${date.getDate()}`;
    });

    const costs = sortedData.map(d => d.total_credit_used);

    // 计算7日移动平均
    const movingAvg = this.calculateMovingAverage(costs, 7);

    // 检测是否为移动设备
    const isMobile = window.innerWidth <= 768;

    this.charts.costTrend = new Chart(ctx, {
      type: 'line',
      data: {
        labels: labels,
        datasets: [
          {
            label: this.t('dailyCost'),
            data: costs,
            borderColor: this.colors.primary,
            backgroundColor: `${this.colors.primary}20`,
            fill: true,
            tension: 0.3,
            pointRadius: isMobile ? 3 : 4,
            pointHoverRadius: isMobile ? 5 : 6
          },
          {
            label: this.t('movingAverage7d'),
            data: movingAvg,
            borderColor: this.colors.danger,
            borderDash: [5, 5],
            fill: false,
            tension: 0.3,
            pointRadius: 0
          }
        ]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        interaction: {
          mode: 'index',
          intersect: false
        },
        plugins: {
          legend: {
            display: true,
            position: 'top',
            align: isMobile ? 'start' : 'end',
            labels: {
              padding: isMobile ? 6 : 10,
              font: {
                size: isMobile ? 11 : 12
              },
              boxWidth: isMobile ? 12 : 15
            }
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const label = context.dataset.label;
                const value = context.parsed.y;
                return `${label}: ${this.currency(value.toFixed(2))}`;
              }
            }
          }
        },
        scales: {
          x: {
            ticks: {
              font: {
                size: isMobile ? 10 : 11
              }
            }
          },
          y: {
            beginAtZero: true,
            ticks: {
              callback: (value) => this.currency(value.toFixed(0)),
              font: {
                size: isMobile ? 10 : 11
              }
            }
          }
        }
      }
    });
  }

  /**
   * 2. 模型费用分布图 - 饼图显示各模型占比
   */
  // 同一个模型在“费用分布”和“调用分布”两张图里保持同一种颜色：颜色按费用排名分配，
  // 调用分布图沿用共有模型的颜色；只在一张图里出现的模型取该图尚未使用的色板颜色，
  // 保证每张图内各扇区颜色互不相同
  assignModelColors(usageSummary) {
    const models = Object.entries(usageSummary || {}).map(([model, stats]) => ({
      model,
      cost: stats.model_stats.CreditUsed || 0,
      requests: stats.model_stats.Requests || 0
    }));
    const byCost = [...models].sort((a, b) => b.cost - a.cost).slice(0, 8);
    const byRequests = [...models].sort((a, b) => b.requests - a.requests).slice(0, 8);

    const assign = (ranked, known) => {
      const colors = new Map();
      for (const { model } of ranked) {
        if (known.has(model)) colors.set(model, known.get(model));
      }
      const taken = new Set(colors.values());
      const free = this.chartColors.filter(color => !taken.has(color));
      for (const { model } of ranked) {
        if (!colors.has(model)) colors.set(model, free.shift() || this.overflowColor);
      }
      return colors;
    };
    const cost = assign(byCost, new Map());
    return { cost, requests: assign(byRequests, cost) };
  }

  initModelDistributionChart(usageSummary) {
    const ctx = document.getElementById('modelDistributionChart');
    if (!ctx || !usageSummary) return;

    // 转换数据格式并排序
    const modelData = Object.entries(usageSummary)
      .map(([model, stats]) => ({
        model: model,
        cost: stats.model_stats.CreditUsed || 0,
        requests: stats.model_stats.Requests || 0
      }))
      .sort((a, b) => b.cost - a.cost)
      .slice(0, 8); // 只显示前8个

    const labels = modelData.map(d => d.model);
    const data = modelData.map(d => d.cost);
    const total = data.reduce((a, b) => a + b, 0);
    const modelColors = this.assignModelColors(usageSummary).cost;

    // 检测是否为移动设备
    const isMobile = window.innerWidth <= 768;

    // 智能截断模型名称
    const truncateLabel = (label, maxLength = isMobile ? 20 : 30) => {
      if (label.length <= maxLength) return label;
      return label.substring(0, maxLength - 3) + '...';
    };

    this.charts.modelDistribution = new Chart(ctx, {
      type: 'doughnut',
      data: {
        labels: labels,
        datasets: [{
          data: data,
          backgroundColor: labels.map(model => modelColors.get(model)),
          borderWidth: 2,
          borderColor: '#fff',
          hoverOffset: 6
        }]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        cutout: '60%',
        plugins: {
          legend: {
            position: isMobile ? 'bottom' : 'right',
            labels: {
              padding: isMobile ? 8 : 15,
              font: {
                size: isMobile ? 11 : 12
              },
              boxWidth: isMobile ? 12 : 15,
              generateLabels: (chart) => {
                const dataset = chart.data.datasets[0];
                return chart.data.labels.map((label, i) => {
                  const value = dataset.data[i];
                const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0';
                const truncatedLabel = truncateLabel(label);
                return {
                  text: `${truncatedLabel}: ${percentage}%`,
                    fillStyle: dataset.backgroundColor[i],
                    hidden: false,
                    index: i
                  };
                });
              }
            }
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const label = context.label;
                const value = context.parsed;
                const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0';
                return [
                  `${label}`,
                  `${this.t('cost')}: ${this.currency(value.toFixed(2))}`,
                  `${this.t('share')}: ${percentage}%`
                ];
              }
            }
          }
        }
      }
    });
  }

  /**
   * 3. 模型调用分布图 - 饼图显示请求占比
   */
  initModelRequestDistributionChart(usageSummary) {
    const ctx = document.getElementById('modelCallDistributionChart');
    if (!ctx || !usageSummary) return;

    const modelData = Object.entries(usageSummary)
      .map(([model, stats]) => ({
        model: model,
        requests: stats.model_stats.Requests || 0
      }))
      .sort((a, b) => b.requests - a.requests)
      .slice(0, 8);

    const labels = modelData.map(d => d.model);
    const data = modelData.map(d => d.requests);
    const total = data.reduce((a, b) => a + b, 0);
    const modelColors = this.assignModelColors(usageSummary).requests;

    const isMobile = window.innerWidth <= 768;

    const truncateLabel = (label, maxLength = isMobile ? 20 : 30) => {
      if (label.length <= maxLength) return label;
      return label.substring(0, maxLength - 3) + '...';
    };

    this.charts.modelRequestDistribution = new Chart(ctx, {
      type: 'doughnut',
      data: {
        labels: labels,
        datasets: [{
          data: data,
          backgroundColor: labels.map(model => modelColors.get(model)),
          borderWidth: 2,
          borderColor: '#fff',
          hoverOffset: 6
        }]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        cutout: '60%',
        plugins: {
          legend: {
            position: isMobile ? 'bottom' : 'right',
            labels: {
              padding: isMobile ? 8 : 15,
              font: {
                size: isMobile ? 11 : 12
              },
              boxWidth: isMobile ? 12 : 15,
              generateLabels: (chart) => {
                const dataset = chart.data.datasets[0];
                return chart.data.labels.map((label, i) => {
                  const value = dataset.data[i];
                  const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0';
                  const truncatedLabel = truncateLabel(label);
                  return {
                    text: `${truncatedLabel}: ${percentage}%`,
                    fillStyle: dataset.backgroundColor[i],
                    hidden: false,
                    index: i
                  };
                });
              }
            }
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const label = context.label;
                const value = context.parsed;
                const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0';
                return [
                  `${label}`,
                  `${this.t('requests')}: ${value.toLocaleString()}`,
                  `${this.t('share')}: ${percentage}%`
                ];
              }
            }
          }
        }
      }
    });
  }

  /**
   * 4. 每日趋势统计 - 可切换指标
   */
  initDailyTrendChart(dailyCosts) {
    const ctx = document.getElementById('dailyTrendChart');
    if (!ctx || !dailyCosts || dailyCosts.length === 0) return;
    const container = ctx.closest('.chart-container');
    if (container && container.classList.contains('hidden')) return;

    this.dailyTrendData = [...dailyCosts].sort((a, b) =>
      this.parseDayTimestamp(a) - this.parseDayTimestamp(b)
    );

    this.bindDailyTrendControls();
    this.renderDailyTrendChart();
  }

  bindDailyTrendControls() {
    const container = document.getElementById('insightDailyTrendControls');
    if (!container) return;

    if (!this.dailyTrendControlsHandler) {
      this.dailyTrendControlsHandler = (event) => {
        const btn = event.target.closest('[data-metric]');
        if (!btn) return;
        const metric = btn.getAttribute('data-metric');
        if (!metric || metric === this.dailyTrendMetric) return;
        this.dailyTrendMetric = metric;
        this.updateDailyTrendControls();
        this.renderDailyTrendChart();
      };
    }

    container.removeEventListener('click', this.dailyTrendControlsHandler);
    container.addEventListener('click', this.dailyTrendControlsHandler);

    this.updateDailyTrendControls();
  }

  updateDailyTrendControls() {
    const container = document.getElementById('insightDailyTrendControls');
    if (!container) return;
    container.querySelectorAll('[data-metric]').forEach(btn => {
      btn.classList.toggle('active', btn.getAttribute('data-metric') === this.dailyTrendMetric);
    });
  }

  renderDailyTrendChart() {
    const ctx = document.getElementById('dailyTrendChart');
    if (!ctx || !this.dailyTrendData || this.dailyTrendData.length === 0) return;

    const labels = this.dailyTrendData.map((day) => this.formatShortDate(day));

    let data = [];
    let label = '';
    let color = this.colors.primary;
    let formatter = (value) => value.toLocaleString();

    switch (this.dailyTrendMetric) {
      case 'requests':
        data = this.dailyTrendData.map(d => d.total_requests || 0);
        label = this.t('requests');
        color = this.colors.success;
        break;
      case 'searches':
        data = this.dailyTrendData.map(d => d.total_query_n || 0);
        label = this.t('searches');
        color = this.colors.cyan;
        break;
      case 'tokens':
        data = this.dailyTrendData.map(d => this.getTokenSummary(d).processedTotal);
        label = this.t('tokens');
        color = this.colors.warning;
        break;
      case 'images':
        data = this.dailyTrendData.map(d => d.total_image_n || 0);
        label = this.t('images');
        color = this.colors.pink;
        break;
      case 'cost':
      default:
        data = this.dailyTrendData.map(d => d.total_credit_used || 0);
        label = this.t('cost');
        color = this.colors.primary;
        formatter = (value) => this.currency(Number(value).toFixed(2));
        break;
    }

    const isMobile = window.innerWidth <= 768;

    if (this.charts.dailyTrend) {
      this.charts.dailyTrend.destroy();
    }

    this.charts.dailyTrend = new Chart(ctx, {
      type: 'line',
      data: {
        labels: labels,
        datasets: [
          {
            label: label,
            data: data,
            borderColor: color,
            backgroundColor: `${color}20`,
            fill: true,
            tension: 0.35,
            pointRadius: isMobile ? 3 : 4,
            pointHoverRadius: isMobile ? 5 : 6
          }
        ]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        interaction: {
          mode: 'index',
          intersect: false
        },
        plugins: {
          legend: {
            display: false
          },
          tooltip: {
            callbacks: {
              label: (context) => {
                const value = context.parsed.y;
                return `${label}: ${formatter(value)}`;
              }
            }
          }
        },
        scales: {
          x: {
            ticks: {
              font: {
                size: isMobile ? 10 : 11
              }
            }
          },
          y: {
            beginAtZero: true,
            ticks: {
              callback: (value) => formatter(value),
              font: {
                size: isMobile ? 10 : 11
              }
            }
          }
        }
      }
    });
  }

  parseDayTimestamp(day) {
    if (!day) return 0;
    if (typeof day.timestamp === 'number') {
      return day.timestamp * 1000;
    }
    if (typeof day.date === 'string') {
      const parsed = Date.parse(day.date);
      if (!Number.isNaN(parsed)) {
        return parsed;
      }
    }
    return 0;
  }

  formatShortDate(day) {
    const ts = this.parseDayTimestamp(day);
    if (!ts) return '-';
    const date = new Date(ts);
    return `${date.getMonth() + 1}/${date.getDate()}`;
  }

  normalizeTokenSummary(summary = {}) {
    const toNumber = (value) => {
      const num = Number(value);
      return Number.isFinite(num) ? num : 0;
    };
    return {
      inputTotal: toNumber(summary.input_total ?? summary.inputTotal),
      cacheRead: toNumber(summary.cache_read ?? summary.cacheRead),
      cacheWrite: toNumber(summary.cache_write ?? summary.cacheWrite),
      cacheRelated: toNumber(summary.cache_related ?? summary.cacheRelated),
      outputTotal: toNumber(summary.output_total ?? summary.outputTotal),
      processedTotal: toNumber(summary.processed_total ?? summary.processedTotal)
    };
  }

  getTokenSummary(day) {
    if (day && day.token_summary && typeof day.token_summary === 'object') {
      return this.normalizeTokenSummary(day.token_summary);
    }

    const prompt = Number(day?.total_prompt) || 0;
    const completion = Number(day?.total_completion) || 0;
    const total = day?.total_cached_details || {};
    const promptDetails = day?.total_prompt_details || {};
    const cacheWrite = Number(total.cache_creation_input_tokens) || 0;
    const anthropicCacheRead = Number(total.cache_read_input_tokens) || 0;
    let cacheRead = anthropicCacheRead;
    if (cacheRead <= 0) {
      cacheRead =
        (Number(total.text_tokens) || 0) +
        (Number(total.audio_tokens) || 0) +
        (Number(total.image_tokens) || 0) ||
        (Number(total.cached_tokens) || 0) ||
        (Number(promptDetails.cached_tokens) || 0);
    }

    const inputTotal =
      cacheWrite > 0 || anthropicCacheRead > 0
        ? prompt + anthropicCacheRead + cacheWrite
        : prompt;

    return {
      inputTotal,
      cacheRead,
      cacheWrite,
      cacheRelated: cacheRead + cacheWrite,
      outputTotal: completion,
      processedTotal: inputTotal + completion
    };
  }

  /**
   * 计算移动平均
   */
  calculateMovingAverage(data, period) {
    const result = [];
    for (let i = 0; i < data.length; i++) {
      if (i < period - 1) {
        result.push(null);
      } else {
        const sum = data.slice(i - period + 1, i + 1).reduce((a, b) => a + b, 0);
        result.push(sum / period);
      }
    }
    return result;
  }

  /**
   * 销毁所有图表
   */
  destroyCharts() {
    Object.values(this.charts).forEach(chart => {
      if (chart) {
        chart.destroy();
      }
    });
    this.charts = {
      costTrend: null,
      modelDistribution: null,
      modelRequestDistribution: null,
      dailyTrend: null
    };

    if (this.dailyTrendControlsHandler) {
      const container = document.getElementById('insightDailyTrendControls');
      if (container) {
        container.removeEventListener('click', this.dailyTrendControlsHandler);
      }
    }
    this.dailyTrendData = null;
  }

}

// 导出到全局
window.InsightCharts = InsightCharts;
