'use strict';
'require view';
'require form';

return view.extend({
	render: function() {
		const m = new form.Map('wrtflow', _('WRTFlow 采集与转发'),
			_('保存并应用后会重启采集服务，不会影响网络接口或防火墙配置。多网络、排除规则和数据保留策略请在“流量监测”页面设置。'));
		const main = m.section(form.NamedSection, 'main', 'monitor', _('采集与历史目录'));
		for (const name of ['lan', 'wan']) {
			const field = main.option(form.Value, name, name === 'lan' ? _('默认 LAN 网络名') : _('默认 WAN 网络名'));
			field.default = name;
			field.rmempty = false;
			field.validate = function(section, value) {
				return /^[a-zA-Z0-9_]{1,32}$/.test(value) || _('请填写网络名，仅支持字母、数字和下划线，最多 32 个字符。');
			};
		}
		const path = main.option(form.Value, 'history', _('历史数据目录'),
			_('修改目录不会自动迁移旧数据，请先自行备份。须填写以 /wrtflow 结尾的专用路径；放在 /tmp 下的数据重启后会丢失。'));
		path.default = '/usr/lib/wrtflow';
		path.rmempty = false;
		const validPath = value => new TextEncoder().encode(value).byteLength <= 240 && !/\\|[\x00-\x1f]|\/\.?\.?($|\/)/.test(value);
		path.validate = function(section, value) {
			return validPath(value) && /^\/(?:etc|mnt|tmp|usr\/lib)\//.test(value) && value.endsWith('/wrtflow')
				|| _('请填写 /etc、/mnt、/tmp 或 /usr/lib 下以 /wrtflow 结尾的路径，不超过 240 字节。');
		};
		const mount = main.option(form.Value, 'mount', _('外部挂载点'),
			_('仅在历史目录位于 /mnt 下时需要填写。留空则默认检查上一级目录是否已挂载；如存放在外接磁盘的子目录中，请填写实际挂载点。'));
		mount.validate = function(section, value) {
			const dir = path.formvalue(section) || '';
			return !value || validPath(value) && value.startsWith('/mnt/') && (dir + '/').startsWith(value + '/')
				|| _('请填写包含历史目录的 /mnt 挂载点；非 /mnt 目录请留空。');
		};
		const s = m.section(form.TableSection, 'relay', _('内网服务'),
			_('通过 Socat 或反向代理访问内网服务时，可在此登记服务的内网 IP 和端口，以便将流量归入对应终端（仅用于统计，不会放行防火墙）。同一服务有多个公网入口时只需填一条；路由器本机访问该端口也会计入。最多 32 条。'));
		s.anonymous = true;
		s.addremove = true;
		s.addbtntitle = _('添加规则');

		let o = s.option(form.Flag, 'enabled', _('启用'));
		o.default = '1';
		o.rmempty = false;

		o = s.option(form.Value, 'ip', _('内网 IP'));
		o.datatype = 'or(ip4addr("nomask"),ip6addr("nomask"))';
		o.placeholder = '192.168.1.20';
		o.rmempty = false;

		o = s.option(form.ListValue, 'proto', _('协议'));
		o.value('tcp', 'TCP');
		o.value('udp', 'UDP');
		o.default = 'tcp';
		o.rmempty = false;

		o = s.option(form.Value, 'port', _('服务端口'));
		o.datatype = 'and(uinteger,range(1,65535))';
		o.placeholder = '443';
		o.rmempty = false;

		return m.render().then(function(node) {
			// Existing sessions may still carry the previous read-only ACL.
			// LuCI checks UCI write access when loading the map.
			if (m.readonly) {
				node.insertBefore(E('div', { 'class': 'alert-message notice', 'role': 'status' }, [
					E('strong', {}, _('当前为只读模式，无法修改设置。')),
					E('span', {}, _('如果刚升级过 WRTFlow，请重新登录 LuCI 刷新权限；若仍无法修改，请联系管理员。')),
					' ',
					E('a', { 'href': L.url('admin/logout') }, _('退出登录'))
				]), node.firstChild);
			}
			node.appendChild(E('p', { 'class': 'cbi-map-descr' }, [
				E('a', { 'href': L.url('admin/status/wrtflow') }, _('返回流量监测'))
			]));
			return node;
		});
	}
});
