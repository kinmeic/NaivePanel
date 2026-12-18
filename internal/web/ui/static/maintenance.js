(() => {
  const root = document.getElementById('maintenance');
  const byId = id => document.getElementById(id);
  const buttons = root.querySelectorAll('[data-task]');
  const refresh = byId('refresh-maintenance');
  const error = byId('maintenance-error');
  const services = byId('service-list');
  const log = byId('task-log');
  const titles = {install:'初始化环境', preview:'检测更新', upgrade:'安装升级', scan:'扫描服务', services:'重启服务', reboot:'系统重启'};
  let state, timer, pending = false;
  const active = job => ['queued', 'running', 'rebooting'].includes(job.status);
  const chosen = () => Array.from(services.querySelectorAll(':checked'), el => el.value);

  function controls() {
    refresh.disabled = pending;
    buttons.forEach(button => {
      const task = button.dataset.task;
      button.disabled = pending || !state || !!state.problem || active(state.job) ||
        (task !== 'install' && task !== 'reboot' && !state.ready) ||
        (task === 'upgrade' && !state.canUpgrade) ||
        (task === 'services' && !chosen().length);
    });
  }

  function message(text) {
    error.textContent = text;
    error.classList.toggle('hidden', !text);
  }

  function render(data) {
    const job = data.job;
    const changed = state?.job.id !== job.id || state?.job.status !== job.status;
    state = data;
    message(data.problem);
    byId('maintenance-ready').textContent = data.problem ? '不可用' : data.ready ? '已就绪' : '待初始化';
    byId('reboot-summary').textContent = data.reboot ? '系统建议重启以应用更新。' : '未检测到系统重启标记。';
    byId('reboot-summary').className = data.reboot ? 'warn' : '';
    byId('task-time').textContent = job.created ? new Date(job.created * 1000).toLocaleString() : '';
    const phase = byId('task-phase');
    const status = {failed:'失败 · ', unknown:'待核查 · '};
    phase.textContent = job.id ? titles[job.action] + ' · ' + (status[job.status] || '') + job.phase : '暂无维护任务';
    phase.className = status[job.status] ? 'warn' : job.status === 'done' ? 'ok' : '';
    const follow = changed || log.scrollHeight - log.scrollTop - log.clientHeight < 32;
    log.textContent = data.log;
    if (follow) log.scrollTop = log.scrollHeight;
    const list = byId('package-list');
    const packages = job.packages || [];
    list.classList.toggle('hidden', !packages.length);
    list.querySelector('pre').textContent = packages.join('\n');
    byId('package-summary').textContent = job.action !== 'preview' || job.status !== 'done'
      ? '刷新软件源并模拟升级，确认计划后再安装。'
      : !packages.length ? '当前没有可安装的更新。'
      : data.canUpgrade ? packages.length + ' 个包待安装或升级，请在检测后一小时内确认。' : '计划已失效，请重新检测。';
    const names = job.services || [];
    byId('service-summary').textContent = names.length ? names.length + ' 个服务待重启'
      : job.status === 'done' && ['scan','upgrade','services'].includes(job.action) ? '没有待重启的服务。' : '升级后自动扫描，也可单独扫描。';
    if (changed) {
      services.replaceChildren();
      names.forEach(name => {
        const label = document.createElement('label');
        const box = document.createElement('input');
        box.type = 'checkbox';
        box.value = name;
        box.checked = job.status === 'done' && job.action !== 'services';
        label.append(box, ' ' + name);
        services.append(label);
      });
    }
  }

  async function request(path, options) {
    const response = await fetch(root.dataset.url + '/' + path, {cache:'no-store', ...options});
    if (response.redirected) {
      location.assign(response.url);
      throw new Error('登录已过期');
    }
    if (!response.ok) throw new Error((await response.text()).slice(0, 500) || 'HTTP ' + response.status);
    return response;
  }

  async function update(task) {
    if (pending) return;
    const selected = chosen();
    const prompts = {
      install:'检查运维环境并按需通过 APT 安装 needrestart？',
      upgrade:'确认已核对升级计划并完成备份？将保留本地修改的配置，软件包安装脚本可能立即重启服务。',
      services:'以下服务将短暂中断，确认重启？\n' + selected.join('\n'),
      reboot:'确认立即重启整台服务器？所有连接将中断，重新上线后可能需要再次登录。'
    };
    if (task && prompts[task] && !confirm(prompts[task])) return;
    pending = true;
    clearTimeout(timer);
    controls();
    try {
      if (task) {
        const body = new URLSearchParams({_csrf:root.dataset.csrf, source:state.job.id, confirm:task});
        if (task === 'services') selected.forEach(name => body.append('chosen',name));
        await request(task, {method:'POST',body});
      }
      render(await (await request('status')).json());
      if (active(state.job)) timer = setTimeout(update, 2000);
      else if (state.canUpgrade) timer = setTimeout(update, 60000);
    } catch (e) {
      message(e.message + '。正在重新查询任务状态…');
      state = null;
      timer = setTimeout(update, 5000);
    } finally {
      pending = false;
      controls();
    }
  }
  services.addEventListener('change', controls);
  buttons.forEach(button => button.addEventListener('click', () => update(button.dataset.task)));
  refresh.addEventListener('click', () => update());
  update();
})();
