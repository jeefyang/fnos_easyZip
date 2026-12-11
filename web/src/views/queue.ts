import type { AppState, Job, JobFilter } from "../types";
import {
  esc, fmtBytes, fmtEta, fmtSpeed, fmtWhen, icon, jobStateMeta
} from "../ui";

function pageHead(s: AppState): string {
  const active = s.jobs.filter((job) => ["queued", "running", "waiting_password", "cancelling"].includes(job.state)).length;
  return '<div class="pagehead"><div><h1>队列</h1><p>解压与压缩任务都在这里，不设独立任务页</p></div>' +
    '<div class="pagehead-actions"><span class="head-count">' + active + ' 个进行中</span>' +
    '<button class="btn small ghost" data-action="clear-finished">' + icon("trash") + "清空已完成</button></div></div>";
}

function matches(job: Job, filter: JobFilter): boolean {
  if (filter === "all") return true;
  if (filter === "running") return ["queued", "running", "waiting_password", "cancelling"].includes(job.state);
  if (filter === "done") return job.state === "done";
  return job.state === "failed" || job.state === "cancelled";
}

function jobTypeLabel(job: Job): string {
  return job.kind === "extract" ? "解压" : "压缩";
}

function progressBlock(job: Job): string {
  if (!job.progress) {
    if (job.state === "queued") {
      return '<div class="job-wait">' + icon("clock") + "排队中 · 第 " + job.order + " 位</div>";
    }
    return "";
  }
  const p = job.progress;
  const hasBytes = p.bytesTotal > 0;
  const first = p.percent + "%" + (hasBytes ? " · " + fmtBytes(p.bytesDone) + " / " + fmtBytes(p.bytesTotal) : "");
  const second = p.speedBps > 0 ? fmtSpeed(p.speedBps) + " · 剩余 " + fmtEta(p.etaSec) : "";
  return '<div class="job-progress">' +
    '<div class="bar"><span style="width:' + Math.max(0, Math.min(100, p.percent)) + '%"></span></div>' +
    '<div class="progress-meta"><span>' + first + "</span>" +
    (second ? "<span>" + second + "</span>" : "") + "</div>" +
    (job.currentFile ? '<div class="current-file">' + icon("fileText") + esc(job.currentFile) + "</div>" : "") +
    "</div>";
}

function passwordBlock(job: Job): string {
  if (job.state !== "waiting_password") return "";
  return '<form class="job-password" data-form="job-password" data-id="' + esc(job.id) + '">' +
    '<input type="password" name="password" placeholder="输入密码，回车继续" autocomplete="off">' +
    '<button class="btn small primary" type="submit">继续</button>' +
    '<label class="checkline"><input type="checkbox" name="save" checked> 存入密码库</label>' +
    '<span class="muted">已尝试 ' + job.passwordTried + " 条</span>" +
    (job.passwordConflict ? '<span class="field-hint">密码或数据错误</span>' : "") + "</form>";
}

function detailsBlock(job: Job): string {
  return '<div class="job-details">' +
    '<div class="detail-grid">' +
    '<div><span>来源</span><b title="' + esc(job.source.join("\n")) + '">' + esc(job.source[0] || "—") +
    (job.source.length > 1 ? " 等 " + job.source.length + " 个" : "") + "</b></div>" +
    '<div><span>落点</span><b>' + esc(job.dest || "解压时按智能规则决定") + "</b></div>" +
    '<div><span>尝试</span><b>' + job.attempts + " 次</b></div>" +
    '<div><span>结束</span><b>' + fmtWhen(job.endedAt) + "</b></div>" +
    "</div>" +
    (job.volumes && job.volumes.isVolume ? '<div class="detail-line">卷组 ' + job.volumes.first + "/" + job.volumes.total +
      (job.volumes.missing.length ? " · 缺 " + job.volumes.missing.join(", ") + " 卷" : " · 分卷齐全") + "</div>" : "") +
    (job.log && job.log.length ? '<pre class="job-log">' + esc(job.log.join("\n")) + "</pre>" : "") +
    "</div>";
}

function jobCard(s: AppState, job: Job): string {
  const meta = jobStateMeta(job.state);
  const open = s.detailJobId === job.id;
  const active = ["queued", "running", "waiting_password", "cancelling"].includes(job.state);
  const canRetry = job.state === "failed" || job.state === "cancelled";
  const volume = job.volumes && job.volumes.isVolume
    ? '<span class="badge soft">卷组 ' + job.volumes.first + "/" + job.volumes.total + "</span>"
    : "";
  const reorderable = job.state === "queued" || job.state === "waiting_password";
  const canRemedy = job.kind === "extract" && job.state === "done" && Boolean(job.dest);
  const canRetryDelete = job.kind === "extract" && job.state === "done" &&
    job.warnings.some((warning) => warning.code.startsWith("SOURCE_DELETE_"));
  return '<article class="job-card' + (reorderable ? " reorderable" : "") + '" data-job-id="' + esc(job.id) + '"' +
    (reorderable ? ' data-reorder="1"' : "") + ">" +
    '<div class="job-icon ' + job.kind + (reorderable ? " drag-handle" : "") + '"' +
    (reorderable ? ' draggable="true" title="拖动调整顺序"' : "") + ">" +
    icon(job.kind === "extract" ? "archive" : "compress") + "</div>" +
    '<div class="job-main">' +
    '<div class="job-top"><div class="job-name">' + esc(job.name) + "</div>" +
    '<span class="job-state ' + meta.cls + '">' + meta.label + "</span>" +
    '<span class="job-kind">' + jobTypeLabel(job) + "</span>" + volume + "</div>" +
    '<div class="job-sub">' + icon("clock") + fmtWhen(job.createdAt) +
    '<span class="dot"></span>' + job.source.length + " 个来源" +
    (job.error ? '<span class="dot"></span><span class="error-text">' + esc(job.error.code) + "</span>" : "") + "</div>" +
    progressBlock(job) + passwordBlock(job) +
    (job.error ? '<div class="job-error">' + icon("alert") + "<div><b>" + esc(job.error.message) + "</b>" +
      (job.error.hint ? "<small>" + esc(job.error.hint) + "</small>" : "") + "</div></div>" : "") +
    (job.warnings.length ? '<div class="job-warnings">' + job.warnings.map((warning) =>
      '<div>' + icon("info") + esc(warning.message) + "</div>").join("") + "</div>" : "") +
    (open ? detailsBlock(job) : "") +
    "</div>" +
    '<div class="job-acts">' +
    (active && job.state !== "cancelling" ? '<button class="btn small ghost" data-action="cancel-job" data-id="' +
      esc(job.id) + '">取消</button>' : "") +
    (job.state === "cancelling" ? '<button class="btn small ghost" disabled>取消中</button>' : "") +
    (canRetry ? '<button class="btn small" data-action="retry-job" data-id="' + esc(job.id) + '">' +
      icon("retry") + "重试</button>" : "") +
    (canRetryDelete ? '<button class="btn small ghost" data-action="retry-delete" data-id="' + esc(job.id) +
      '">' + icon("trash") + "重试删除</button>" : "") +
    (canRemedy ? '<button class="btn small ghost" data-action="encoding-remedy" data-id="' + esc(job.id) +
      '">' + icon("refresh") + "修复文件名</button>" : "") +
    '<button class="btn small ghost" data-action="toggle-details" data-id="' + esc(job.id) + '">' +
    (open ? "收起" : "详情") + "</button></div></article>";
}

export function renderQueue(s: AppState): string {
  const counts: Record<JobFilter, number> = {
    all: s.jobs.length,
    running: s.jobs.filter((job) => matches(job, "running")).length,
    done: s.jobs.filter((job) => matches(job, "done")).length,
    failed: s.jobs.filter((job) => matches(job, "failed")).length
  };
  const filters: { key: JobFilter; label: string }[] = [
    { key: "all", label: "全部" },
    { key: "running", label: "进行中" },
    { key: "done", label: "已完成" },
    { key: "failed", label: "失败" }
  ];
  const jobs = s.jobs.filter((job) => matches(job, s.queueFilter));
  return '<div class="page">' + pageHead(s) +
    '<div class="queue-chips">' + filters.map((filter) =>
      '<button class="chip' + (s.queueFilter === filter.key ? " on" : "") + '" data-action="queue-filter" data-filter="' +
      filter.key + '">' + filter.label + '<span>' + counts[filter.key] + "</span></button>").join("") + "</div>" +
    '<div class="job-list">' + (jobs.length ? jobs.map((job) => jobCard(s, job)).join("") :
      '<div class="empty compact"><h2>没有任务</h2><p>解压或压缩后会在这里排队。</p></div>') + "</div>" +
    (s.jobsCursor ? '<div class="job-more"><button class="btn small ghost" data-action="load-more-jobs">' +
      icon("chevronDown") + "加载更多历史</button></div>" : "") + "</div>";
}
