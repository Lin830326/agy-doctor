import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps';
import { z } from 'zod';

interface Finding {
  code: string;
  severity: 'error' | 'warning' | 'info';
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
  beforeScore: number;
  afterScore: number;
  applied: FixAction[];
  skipped: FixAction[];
  afterReport?: Report;
}

interface PluginInfo {
  name: string;
  dirName: string;
  scope: string;
  path: string;
  displayName?: string;
  version?: string;
  description?: string;
  disabledByDefault?: boolean;
  hasHooks: boolean;
  hasMcp: boolean;
  mcpServers?: string[];
  skills?: string[];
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
  globalConfigDir: string;
  workspaceDir?: string;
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

const app = new App({ name: 'AGY Doctor', version: '0.1.0' }, {});

let currentReport: Report | null = null;
let activeTab: 'findings' | 'plugins' | 'skills' | 'rules' = 'findings';
let activeSeverity: 'all' | 'error' | 'warning' | 'info' = 'all';
let canMessage = false;
let canUpdateContext = false;

const el = {
  subtitle: document.getElementById('subtitle')!,
  scorePill: document.getElementById('score-pill')!,
  scoreVal: document.getElementById('score-val')!,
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

function toFileURI(rawPath: string): string {
  const normalized = rawPath.replace(/\\/g, '/');
  if (normalized.startsWith('/')) {
    return `file://${encodeURI(normalized)}`;
  }
  return `file:///${encodeURI(normalized)}`;
}

async function openInAuxPane(filePath: string) {
  try {
    await app.request(
      {
        method: 'com.google.antigravity/toggle-aux-pane',
        params: { tabType: 'fileView', uri: toFileURI(filePath) },
      },
      z.object({ isError: z.boolean().optional() }).passthrough(),
    );
  } catch {
    el.statusNote.textContent = `Path: ${filePath}`;
  }
}

function escapeHTML(str: string): string {
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  return `${(n / 1024).toFixed(1)} KiB`;
}

function renderReport(report: Report) {
  currentReport = report;
  const s = report.summary;

  el.scoreVal.textContent = String(s.healthScore);
  el.scorePill.classList.remove('good', 'warn', 'bad');
  if (s.healthScore >= 85) el.scorePill.classList.add('good');
  else if (s.healthScore >= 60) el.scorePill.classList.add('warn');
  else el.scorePill.classList.add('bad');

  el.mPlugins.textContent = String(s.pluginCount);
  el.mSkills.textContent = String(s.skillCount);
  el.mRules.textContent = String(s.ruleCount);
  el.mIssues.textContent = `${s.errorCount} / ${s.warnCount}`;

  if (report.workspaceDir && !el.wsInput.value) {
    el.wsInput.value = report.workspaceDir;
  }
  el.subtitle.textContent = report.workspaceDir
    ? `Global + Workspace: ${report.workspaceDir}`
    : `Global config: ${report.globalConfigDir}`;

  el.scanTime.textContent = `Updated ${new Date(report.generatedAt).toLocaleTimeString()}`;

  const fixableCount = (report.findings || []).filter((f) => f.autoFixable).length;
  if (fixableCount > 0) {
    el.fixBannerText.textContent = `${fixableCount} safe auto-fixable issue(s) found (never touches config.json)`;
    el.fixBanner.classList.remove('hidden');
  } else {
    el.fixBanner.classList.add('hidden');
  }

  renderActiveTab();
}

function renderFixResult(res: FixResult) {
  const heading = res.dryRun
    ? `Dry Run Preview (no files written): ${res.applied.length} planned, ${res.skipped.length} skipped`
    : `Auto-Fix Complete: Health Score ${res.beforeScore} -> ${res.afterScore} (${res.applied.length} applied, ${res.skipped.length} skipped)`;

  const itemsHtml = res.applied
    .map(
      (a) =>
        `<li><strong>[${escapeHTML(a.code)}]</strong> ${escapeHTML(a.description)}${a.path ? ` <code>${escapeHTML(a.path)}</code>` : ''}</li>`,
    )
    .join('');

  el.fixLog.innerHTML = `<strong>${escapeHTML(heading)}</strong>${itemsHtml ? `<ul>${itemsHtml}</ul>` : ''}`;
  el.fixLog.classList.remove('hidden');

  if (res.afterReport) {
    renderReport(res.afterReport);
  }
}

async function runAutoFix(dryRun: boolean) {
  el.dryRunBtn.disabled = true;
  el.applyFixBtn.disabled = true;
  el.applyFixBtn.textContent = dryRun ? 'Auto-Fix All' : 'Fixing...';
  try {
    const ws = el.wsInput.value.trim();
    const args: Record<string, unknown> = { dryRun };
    if (ws) args.workspaceDir = ws;
    const res = await app.callServerTool({
      name: 'agy_doctor_fix',
      arguments: args,
    });
    if (res.structuredContent) {
      renderFixResult(res.structuredContent as unknown as FixResult);
    }
  } catch (err) {
    el.statusNote.textContent = `Auto-fix failed: ${String(err)}`;
  } finally {
    el.dryRunBtn.disabled = false;
    el.applyFixBtn.disabled = false;
    el.applyFixBtn.textContent = 'Auto-Fix All';
  }
}

function renderActiveTab() {
  if (!currentReport) return;

  el.sevFilters.classList.toggle('hidden', activeTab !== 'findings');
  el.list.innerHTML = '';

  if (activeTab === 'findings') {
    const items = (currentReport.findings || []).filter(
      (f) => activeSeverity === 'all' || f.severity === activeSeverity,
    );
    if (items.length === 0) {
      el.list.innerHTML = '<div class="empty">No issues found. Your Antigravity environment looks clean!</div>';
      return;
    }
    for (const f of items) {
      const card = document.createElement('div');
      card.className = 'card';
      card.innerHTML = `
        <div class="card-top">
          <span class="card-title">${escapeHTML(f.title)}</span>
          <span>
            ${f.autoFixable ? '<span class="badge ok">Auto-fixable</span> ' : ''}
            <span class="badge ${f.severity}">${f.severity.toUpperCase()} · ${escapeHTML(f.code)}</span>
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
          await app.sendMessage({
            role: 'user',
            content: [
              {
                type: 'text',
                text: `Please help me fix AGY Doctor finding [${f.code}]: ${f.message}${f.path ? ` (path: ${f.path})` : ''}`,
              },
            ],
          });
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
  el.refreshBtn.disabled = true;
  el.refreshBtn.textContent = 'Scanning...';
  try {
    const ws = el.wsInput.value.trim();
    const res = await app.callServerTool({
      name: 'agy_doctor_refresh',
      arguments: ws ? { workspaceDir: ws } : {},
    });
    if (res.structuredContent) {
      renderReport(res.structuredContent as unknown as Report);
    }
  } catch (err) {
    el.statusNote.textContent = `Scan failed: ${String(err)}`;
  } finally {
    el.refreshBtn.disabled = false;
    el.refreshBtn.textContent = 'Rescan';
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
el.wsInput.addEventListener('keydown', (e) => {
  if (e.key === 'Enter') runRefresh();
});

el.attachBtn.addEventListener('click', async () => {
  if (!currentReport || !canUpdateContext) return;
  const s = currentReport.summary;
  const lines = [
    `AGY Doctor Audit Summary (Health Score ${s.healthScore}/100)`,
    `Plugins: ${s.pluginCount} | Skills: ${s.skillCount} | Rules: ${s.ruleCount} | Errors: ${s.errorCount} | Warnings: ${s.warnCount}`,
    ...currentReport.findings
      .slice(0, 10)
      .map((f) => `- [${f.severity.toUpperCase()}][${f.code}] ${f.title}: ${f.message}`),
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
});

app.ontoolinput = ({ arguments: args }) => {
  if (args && typeof args === 'object' && 'workspaceDir' in args && typeof args.workspaceDir === 'string') {
    el.wsInput.value = args.workspaceDir;
  }
  el.list.innerHTML = '<div class="empty">Scanning local Antigravity customizations...</div>';
};

app.ontoolresult = (result) => {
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

  // 若作為獨立入口開啟而尚未收到 toolresult，主動拉一次資料
  setTimeout(() => {
    if (!currentReport) {
      runRefresh();
    }
  }, 250);
}

init();
