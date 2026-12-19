import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps';
import { z } from 'zod';

type Severity = 'error' | 'warning' | 'info';

interface Finding {
  code: string;
  severity: Severity;
  title: string;
  message: string;
  path?: string;
  hint?: string;
  autoFixable?: boolean;
}

interface FixAction {
  code: string;
  path: string;
  description: string;
  status: string;
  reason?: string;
}

interface FixResult {
  dryRun: boolean;
  planHash?: string;
  beforeScore: number;
  afterScore: number;
  applied: FixAction[];
  skipped: FixAction[];
  failed?: FixAction[];
  afterReport?: Report;
}

interface PluginInfo {
  name: string;
  dirName: string;
  scope: string;
  path: string;
  manifestPath?: string;
  displayName?: string;
  version?: string;
  description?: string;
  disabledByDefault?: boolean;
  hasHooks: boolean;
  hasMcp: boolean;
  mcpServers?: string[];
  skills?: string[];
  agents?: string[];
  rules?: string[];
}

interface SkillInfo {
  name: string;
  description?: string;
  scope: string;
  path: string;
  sizeBytes: number;
}

interface RuleInfo {
  name: string;
  scope: string;
  path: string;
  sizeBytes: number;
}

interface Report {
  generatedAt: string;
  scopeMode?: 'environment' | 'plugin';
  globalConfigDir?: string;
  workspaceDir?: string;
  pluginDir?: string;
  summary: {
    pluginCount: number;
    skillCount: number;
    ruleCount: number;
    errorCount: number;
    warnCount: number;
    infoCount: number;
    healthScore: number;
  };
  plugins: PluginInfo[];
  skills: SkillInfo[];
  rules: RuleInfo[];
  findings: Finding[];
}

const app = new App({ name: 'AGY Doctor', version: '0.2.0' }, {});

let currentReport: Report | null = null;
let currentScopeMode: 'environment' | 'plugin' = 'environment';
let currentPluginDir = '';
let lastPreviewPlanHash = '';
let activeTab: 'findings' | 'plugins' | 'skills' | 'rules' = 'findings';
let activeSeverity: 'all' | Severity = 'all';
let canMessage = false;
let canUpdateContext = false;
let reqSeq = 0;
let hostToolReceived = false;
let fallbackTimer: ReturnType<typeof setTimeout> | null = null;

const el = {
  subtitle: document.getElementById('subtitle')!,
  scorePill: document.getElementById('score-pill')!,
  scoreVal: document.getElementById('score-val')!,
  pluginScopePill: document.getElementById('plugin-scope-pill')!,
  pluginScopeLabel: document.getElementById('plugin-scope-label')!,
  exitPluginModeBtn: document.getElementById('exit-plugin-mode-btn') as HTMLButtonElement,
  wsInput: document.getElementById('workspace-input') as HTMLInputElement,
  refreshBtn: document.getElementById('refresh-btn') as HTMLButtonElement,
  attachBtn: document.getElementById('attach-ctx-btn') as HTMLButtonElement,
  mPlugins: document.getElementById('m-plugins')!,
  mSkills: document.getElementById('m-skills')!,
  mRules: document.getElementById('m-rules')!,
  mIssues: document.getElementById('m-issues')!,
  sevFilters: document.getElementById('severity-filters')!,
  fixBanner: document.getElementById('fix-banner')!,
  fixBannerText: document.getElementById('fix-banner-text')!,
  dryRunBtn: document.getElementById('dry-run-btn') as HTMLButtonElement,
  applyFixBtn: document.getElementById('apply-fix-btn') as HTMLButtonElement,
  fixLog: document.getElementById('fix-log')!,
  list: document.getElementById('content-list')!,
  statusNote: document.getElementById('status-note')!,
  scanTime: document.getElementById('scan-time')!,
};

// 按路徑段落安全編碼，正確處理 # / ? / % 與 Windows 磁碟機代號（C:）
function toFileURI(rawPath: string): string {
  const normalized = rawPath.replace(/\\/g, '/');
  const segments = normalized.split('/').map((seg, idx) => {
    if (idx === 0 && /^[A-Za-z]:$/.test(seg)) {
      return seg;
    }
    return encodeURIComponent(seg);
  });
  const encoded = segments.join('/');
  if (encoded.startsWith('/')) {
    return `file://${encoded}`;
  }
  return `file:///${encoded}`;
}

async function openInAuxPane(filePath: string) {
  try {
    const resp = await app.request(
      {
        method: 'com.google.antigravity/toggle-aux-pane',
        params: { tabType: 'fileView', uri: toFileURI(filePath) },
      },
      z.object({ isError: z.boolean().optional() }).passthrough(),
    );
    if (resp && resp.isError) {
      el.statusNote.textContent = `Cannot open in side pane (outside workspace or global view): ${filePath}`;
    }
  } catch {
    el.statusNote.textContent = `Path: ${filePath}`;
  }
}

function escapeHTML(str: string): string {
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeSeverity(sev: string): Severity {
  if (sev === 'error' || sev === 'warning' || sev === 'info') {
    return sev;
  }
  return 'info';
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  return `${(n / 1024).toFixed(1)} KiB`;
}

function setBusy(busy: boolean, label?: string) {
  el.refreshBtn.disabled = busy;
  el.dryRunBtn.disabled = busy;
  el.applyFixBtn.disabled = busy;
  el.exitPluginModeBtn.disabled = busy;
  if (!busy) {
    el.refreshBtn.textContent = 'Rescan';
    el.applyFixBtn.textContent = 'Auto-Fix All';
  } else if (label === 'scan') {
    el.refreshBtn.textContent = 'Scanning...';
  } else if (label === 'fix') {
    el.applyFixBtn.textContent = 'Fixing...';
  }
}

function syncScopeUI() {
  const isPlugin = currentScopeMode === 'plugin' && Boolean(currentPluginDir);
  el.pluginScopePill.classList.toggle('hidden', !isPlugin);
  el.wsInput.classList.toggle('hidden', isPlugin);
  if (isPlugin) {
    el.pluginScopeLabel.textContent = `Single-plugin mode (isolated): ${currentPluginDir}`;
  }
}

function renderReport(report: Report) {
  currentReport = report;
  const s = report.summary;

  // 嚴格區分單外掛模式與全環境模式，徹底阻斷單外掛稽核誤升格成全域修復
  if (report.scopeMode === 'plugin' || (report.pluginDir && !report.globalConfigDir)) {
    currentScopeMode = 'plugin';
    currentPluginDir = report.pluginDir || '';
  } else {
    currentScopeMode = 'environment';
    currentPluginDir = '';
    if (report.workspaceDir && !el.wsInput.value) {
      el.wsInput.value = report.workspaceDir;
    }
  }
  syncScopeUI();

  el.scoreVal.textContent = String(s.healthScore);
  el.scorePill.classList.remove('good', 'warn', 'bad');
  if (s.healthScore >= 85) el.scorePill.classList.add('good');
  else if (s.healthScore >= 60) el.scorePill.classList.add('warn');
  else el.scorePill.classList.add('bad');

  el.mPlugins.textContent = String(s.pluginCount);
  el.mSkills.textContent = String(s.skillCount);
  el.mRules.textContent = String(s.ruleCount);
  el.mIssues.textContent = `${s.errorCount} / ${s.warnCount}`;

  if (currentScopeMode === 'plugin') {
    el.subtitle.textContent = `Plugin target: ${currentPluginDir}`;
  } else if (report.workspaceDir) {
    el.subtitle.textContent = `Global + Workspace: ${report.workspaceDir}`;
  } else {
    el.subtitle.textContent = `Global config: ${report.globalConfigDir || '~/.gemini/config'}`;
  }

  el.scanTime.textContent = `Updated ${new Date(report.generatedAt).toLocaleTimeString()}`;

  const fixableCount = (report.findings || []).filter((f) => f.autoFixable).length;
  if (fixableCount > 0) {
    const scopeHint = currentScopeMode === 'plugin' ? 'this plugin only' : 'active scope';
    el.fixBannerText.textContent = `${fixableCount} safe auto-fixable issue(s) in ${scopeHint} (never touches config.json)`;
    el.fixBanner.classList.remove('hidden');
  } else {
    el.fixBanner.classList.add('hidden');
  }

  renderActiveTab();
}

function renderFixResult(res: FixResult) {
  const applied = res.applied || [];
  const failed = res.failed || [];
  const skipped = res.skipped || [];

  if (res.dryRun && res.planHash) {
    lastPreviewPlanHash = res.planHash;
  } else if (!res.dryRun) {
    lastPreviewPlanHash = '';
  }

  const heading = res.dryRun
    ? `Dry Run Preview (no files written): ${applied.length} planned, ${failed.length} failed, ${skipped.length} skipped`
    : `Auto-Fix Complete: Health Score ${res.beforeScore} -> ${res.afterScore} (${applied.length} applied, ${failed.length} failed, ${skipped.length} skipped)`;

  const appliedHtml = applied
    .map(
      (a) =>
        `<li><strong>[${escapeHTML(a.code)}]</strong> ${escapeHTML(a.description)}${a.path ? ` <code>${escapeHTML(a.path)}</code>` : ''}</li>`,
    )
    .join('');

  const failedHtml = failed
    .map(
      (f) =>
        `<li><strong>[FAILED][${escapeHTML(f.code)}]</strong> ${escapeHTML(f.description)}${f.reason ? ` — ${escapeHTML(f.reason)}` : ''}${f.path ? ` <code>${escapeHTML(f.path)}</code>` : ''}</li>`,
    )
    .join('');

  const skippedHtml = skipped
    .map(
      (s) =>
        `<li><strong>[SKIPPED][${escapeHTML(s.code)}]</strong> ${escapeHTML(s.description)}${s.reason ? ` — ${escapeHTML(s.reason)}` : ''}</li>`,
    )
    .join('');

  el.fixLog.innerHTML = [
    `<strong>${escapeHTML(heading)}</strong>`,
    res.planHash ? `<div class="hint">Plan Hash: <code>${escapeHTML(res.planHash)}</code></div>` : '',
    appliedHtml ? `<ul>${appliedHtml}</ul>` : '',
    failedHtml ? `<div class="fix-section-failed"><strong>Failed actions:</strong><ul>${failedHtml}</ul></div>` : '',
    skippedHtml ? `<div class="fix-section-skipped"><strong>Manual review / skipped:</strong><ul>${skippedHtml}</ul></div>` : '',
  ].join('');
  el.fixLog.classList.remove('hidden');

  if (res.afterReport) {
    renderReport(res.afterReport);
  }
}

async function runAutoFix(dryRun: boolean) {
  const mySeq = ++reqSeq;
  setBusy(true, dryRun ? 'scan' : 'fix');
  try {
    const args: Record<string, unknown> = { dryRun };
    if (currentScopeMode === 'plugin' && currentPluginDir) {
      args.pluginDir = currentPluginDir;
    } else {
      const ws = el.wsInput.value.trim();
      if (ws) args.workspaceDir = ws;
    }
    if (!dryRun && lastPreviewPlanHash) {
      args.expectedPlanHash = lastPreviewPlanHash;
    }
    const res = await app.callServerTool({
      name: 'agy_doctor_fix',
      arguments: args,
    });
    if (mySeq !== reqSeq) return;
    if (res.isError) {
      const errText = res.content?.map((c) => ('text' in c ? c.text : '')).join(' ') || 'Auto-fix returned an error';
      el.statusNote.textContent = `Auto-fix blocked: ${errText}`;
      return;
    }
    if (res.structuredContent) {
      renderFixResult(res.structuredContent as unknown as FixResult);
    }
  } catch (err) {
    if (mySeq === reqSeq) {
      el.statusNote.textContent = `Auto-fix failed: ${String(err)}`;
    }
  } finally {
    if (mySeq === reqSeq) {
      setBusy(false);
    }
  }
}

function renderActiveTab() {
  if (!currentReport) return;

  el.sevFilters.classList.toggle('hidden', activeTab !== 'findings');
  el.list.innerHTML = '';

  if (activeTab === 'findings') {
    const items = (currentReport.findings || []).filter(
      (f) => activeSeverity === 'all' || safeSeverity(f.severity) === activeSeverity,
    );
    if (items.length === 0) {
      el.list.innerHTML = '<div class="empty">No issues found. Your Antigravity environment looks clean!</div>';
      return;
    }
    for (const f of items) {
      const sev = safeSeverity(f.severity);
      const card = document.createElement('div');
      card.className = 'card';
      card.innerHTML = `
        <div class="card-top">
          <span class="card-title">${escapeHTML(f.title)}</span>
          <span>
            ${f.autoFixable ? '<span class="badge ok">Auto-fixable</span> ' : ''}
            <span class="badge ${sev}">${sev.toUpperCase()} · ${escapeHTML(f.code)}</span>
          </span>
        </div>
        <div class="msg">${escapeHTML(f.message)}</div>
        ${f.hint ? `<div class="hint">Hint: ${escapeHTML(f.hint)}</div>` : ''}
        <div class="path-row"></div>
      `;
      const row = card.querySelector('.path-row')!;
      if (f.path) {
        const pathBtn = document.createElement('button');
        pathBtn.className = 'path-link';
        pathBtn.textContent = f.path;
        pathBtn.title = 'Open file in side pane';
        pathBtn.addEventListener('click', () => openInAuxPane(f.path!));
        row.appendChild(pathBtn);
      }
      if (canMessage) {
        const fixBtn = document.createElement('button');
        fixBtn.textContent = 'Ask AGY to Fix';
        fixBtn.addEventListener('click', async () => {
          try {
            await app.sendMessage({
              role: 'user',
              content: [
                {
                  type: 'text',
                  text: `Please help me fix AGY Doctor finding [${f.code}]: ${f.message}${f.path ? ` (path: ${f.path})` : ''}`,
                },
              ],
            });
          } catch (err) {
            el.statusNote.textContent = `Could not send message: ${String(err)}`;
          }
        });
        row.appendChild(fixBtn);
      }
      el.list.appendChild(card);
    }
    return;
  }

  if (activeTab === 'plugins') {
    const items = currentReport.plugins || [];
    if (items.length === 0) {
      el.list.innerHTML = '<div class="empty">No local user plugins discovered.</div>';
      return;
    }
    for (const p of items) {
      const tags: string[] = [];
      if (p.hasMcp) tags.push(`MCP (${p.mcpServers?.length || 0})`);
      if (p.skills?.length) tags.push(`Skills (${p.skills.length})`);
      if (p.agents?.length) tags.push(`Agents (${p.agents.length})`);
      if (p.rules?.length) tags.push(`Rules (${p.rules.length})`);
      if (p.hasHooks) tags.push('Hooks');
      if (p.disabledByDefault) tags.push('Disabled by default');

      const card = document.createElement('div');
      card.className = 'card';
      card.innerHTML = `
        <div class="card-top">
          <span class="card-title">${escapeHTML(p.displayName || p.name)}${p.version ? ` v${escapeHTML(p.version)}` : ''}</span>
          <span class="badge scope">${escapeHTML(p.scope)}</span>
        </div>
        ${p.description ? `<div class="msg">${escapeHTML(p.description)}</div>` : ''}
        <div class="hint">Key: <code>${escapeHTML(p.name)}</code> | Dir: <code>${escapeHTML(p.dirName)}</code>${tags.length ? ` | ${escapeHTML(tags.join(' · '))}` : ''}</div>
      `;
      el.list.appendChild(card);
    }
    return;
  }

  if (activeTab === 'skills') {
    const items = currentReport.skills || [];
    if (items.length === 0) {
      el.list.innerHTML = '<div class="empty">No custom skills discovered.</div>';
      return;
    }
    for (const sk of items) {
      const card = document.createElement('div');
      card.className = 'card';
      card.innerHTML = `
        <div class="card-top">
          <span class="card-title">${escapeHTML(sk.name)}</span>
          <span class="badge scope">${escapeHTML(sk.scope)} · ${formatBytes(sk.sizeBytes)}</span>
        </div>
        ${sk.description ? `<div class="msg">${escapeHTML(sk.description)}</div>` : ''}
        <div class="path-row"></div>
      `;
      const pathBtn = document.createElement('button');
      pathBtn.className = 'path-link';
      pathBtn.textContent = sk.path;
      pathBtn.addEventListener('click', () => openInAuxPane(sk.path));
      card.querySelector('.path-row')!.appendChild(pathBtn);
      el.list.appendChild(card);
    }
    return;
  }

  if (activeTab === 'rules') {
    const items = currentReport.rules || [];
    if (items.length === 0) {
      el.list.innerHTML = '<div class="empty">No GEMINI.md, AGENTS.md, or rule files discovered.</div>';
      return;
    }
    for (const r of items) {
      const card = document.createElement('div');
      card.className = 'card';
      card.innerHTML = `
        <div class="card-top">
          <span class="card-title">${escapeHTML(r.name)}</span>
          <span class="badge scope">${escapeHTML(r.scope)} · ${formatBytes(r.sizeBytes)}</span>
        </div>
        <div class="path-row"></div>
      `;
      const pathBtn = document.createElement('button');
      pathBtn.className = 'path-link';
      pathBtn.textContent = r.path;
      pathBtn.addEventListener('click', () => openInAuxPane(r.path));
      card.querySelector('.path-row')!.appendChild(pathBtn);
      el.list.appendChild(card);
    }
  }
}

async function runRefresh() {
  const mySeq = ++reqSeq;
  lastPreviewPlanHash = '';
  setBusy(true, 'scan');
  try {
    const args: Record<string, unknown> = {};
    if (currentScopeMode === 'plugin' && currentPluginDir) {
      args.pluginDir = currentPluginDir;
    } else {
      const ws = el.wsInput.value.trim();
      if (ws) args.workspaceDir = ws;
    }
    const res = await app.callServerTool({
      name: 'agy_doctor_refresh',
      arguments: args,
    });
    if (mySeq !== reqSeq) return;
    if (res.structuredContent) {
      el.fixLog.classList.add('hidden');
      renderReport(res.structuredContent as unknown as Report);
    }
  } catch (err) {
    if (mySeq === reqSeq) {
      el.statusNote.textContent = `Scan failed: ${String(err)}`;
    }
  } finally {
    if (mySeq === reqSeq) {
      setBusy(false);
    }
  }
}

// 綁定互動事件
document.querySelectorAll<HTMLButtonElement>('.tab').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('.tab').forEach((t) => t.classList.remove('active'));
    btn.classList.add('active');
    activeTab = btn.dataset.tab as typeof activeTab;
    renderActiveTab();
  });
});

document.querySelectorAll<HTMLButtonElement>('.chip').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('.chip').forEach((c) => c.classList.remove('active'));
    btn.classList.add('active');
    activeSeverity = btn.dataset.sev as typeof activeSeverity;
    renderActiveTab();
  });
});

el.refreshBtn.addEventListener('click', runRefresh);
el.dryRunBtn.addEventListener('click', () => runAutoFix(true));
el.applyFixBtn.addEventListener('click', () => runAutoFix(false));
el.exitPluginModeBtn.addEventListener('click', () => {
  currentScopeMode = 'environment';
  currentPluginDir = '';
  lastPreviewPlanHash = '';
  syncScopeUI();
  runRefresh();
});
el.wsInput.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') runRefresh();
});

el.attachBtn.addEventListener('click', async () => {
  if (!currentReport || !canUpdateContext) return;
  try {
    const s = currentReport.summary;
    const lines = [
      `AGY Doctor Audit Summary (Health Score ${s.healthScore}/100)`,
      `Plugins: ${s.pluginCount} | Skills: ${s.skillCount} | Rules: ${s.ruleCount} | Errors: ${s.errorCount} | Warnings: ${s.warnCount}`,
      ...(currentReport.findings || [])
        .slice(0, 10)
        .map((f) => `- [${safeSeverity(f.severity).toUpperCase()}][${f.code}] ${f.title}: ${f.message}`),
    ];
    await app.updateModelContext({
      content: [
        {
          type: 'text',
          text: lines.join('\n'),
          _meta: { 'com.google.antigravity/ui': { label: 'AGY Doctor Audit Summary' } },
        } as never,
      ],
    });
    el.statusNote.textContent = 'Attached audit summary to your next message.';
  } catch (err) {
    el.statusNote.textContent = `Could not attach context: ${String(err)}`;
  }
});

app.ontoolinput = ({ arguments: args }) => {
  hostToolReceived = true;
  if (fallbackTimer) {
    clearTimeout(fallbackTimer);
    fallbackTimer = null;
  }
  if (args && typeof args === 'object') {
    if ('pluginDir' in args && typeof args.pluginDir === 'string' && args.pluginDir.trim()) {
      currentScopeMode = 'plugin';
      currentPluginDir = args.pluginDir.trim();
      syncScopeUI();
    } else if ('workspaceDir' in args && typeof args.workspaceDir === 'string') {
      currentScopeMode = 'environment';
      currentPluginDir = '';
      el.wsInput.value = args.workspaceDir;
      syncScopeUI();
    }
  }
  el.list.innerHTML = '<div class="empty">Scanning local Antigravity customizations...</div>';
};

app.ontoolresult = (result) => {
  hostToolReceived = true;
  if (fallbackTimer) {
    clearTimeout(fallbackTimer);
    fallbackTimer = null;
  }
  if (!result.structuredContent) return;
  const payload = result.structuredContent as Record<string, unknown>;
  if ('afterReport' in payload && 'beforeScore' in payload) {
    renderFixResult(payload as unknown as FixResult);
  } else {
    el.fixLog.classList.add('hidden');
    renderReport(payload as unknown as Report);
  }
};

app.onhostcontextchanged = (ctx) => {
  if (ctx.theme) applyDocumentTheme(ctx.theme);
  if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
};

async function init() {
  try {
    await app.connect();
    const ctx = app.getHostContext();
    if (ctx?.theme) applyDocumentTheme(ctx.theme);
    if (ctx?.styles?.variables) applyHostStyleVariables(ctx.styles.variables);

    const caps = app.getHostCapabilities();
    canMessage = Boolean(caps?.message);
    canUpdateContext = Boolean(caps?.updateModelContext);
    if (canUpdateContext) {
      el.attachBtn.classList.remove('hidden');
    }

    // 僅在作為獨立入口開啟且未收到宿主 toolinput/toolresult 時，主動拉一次初始掃描
    fallbackTimer = setTimeout(() => {
      if (!currentReport && !hostToolReceived) {
        runRefresh();
      }
    }, 300);
  } catch (err) {
    el.statusNote.textContent = `Host connection error: ${String(err)}`;
    el.list.innerHTML = `<div class="empty">Unable to connect to host: ${escapeHTML(String(err))}</div>`;
  }
}

init();
