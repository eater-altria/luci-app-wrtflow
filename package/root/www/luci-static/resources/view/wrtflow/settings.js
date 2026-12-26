'use strict';
'require view';
'require form';

return view.extend({
	render: function() {
		const m = new form.Map('wrtflow', _('WRTFlow 采集与转发'),
			_('应用后会重启采集服务，网络接口和防火墙转发路径保持不变。多网络、排除规则与保留策略请在流量监测内设置。'));
		const main = m.section(form.NamedSection, 'main', 'monitor', _('采集与历史目录'));
		for (const name of ['lan', 'wan']) {
			const field = main.option(form.Value, name, name === 'lan' ? _('默认 LAN 逻辑网络') : _('默认 WAN 逻辑网络'));
			field.default = name;
			field.rmempty = false;
			field.validate = function(section, value) {
				return /^[a-zA-Z0-9_]{1,32}$/.test(value) || _('请填写逻辑网络名，限 32 个字母、数字或下划线。');
			};
		}
		const path = main.option(form.Value, 'history', _('历史目录'),
			_('更改目录不会自动移动旧数据。先备份，选择专用目录，路径须以 /wrtflow 结尾。/tmp 中的数据重启后会丢失。'));
		path.default = '/usr/lib/wrtflow';
		path.rmempty = false;
		const validPath = value => new TextEncoder().encode(value).byteLength <= 240 && !/\\|[\x00-\x1f]|\/\.?\.?($|\/)/.test(value);
		path.validate = function(section, value) {
			return validPath(value) && /^\/(?:etc|mnt|tmp|usr\/lib)\//.test(value) && value.endsWith('/wrtflow')
				|| _('使用 /etc、/mnt、/tmp 或 /usr/lib 下的专用目录，路径最多 240 字节。');
		};
		const mount = main.option(form.Value, 'mount', _('外部挂载点'),
			_('仅适用于 /mnt 下的目录。留空时要求历史目录的上一级已挂载。使用卷内子目录时，请填写实际挂载点。'));
		mount.validate = function(section, value) {
			const dir = path.formvalue(section) || '';
			return !value || validPath(value) && value.startsWith('/mnt/') && (dir + '/').startsWith(value + '/')
				|| _('请填写覆盖历史目录的 /mnt 挂载点，其他目录留空。');
		};
		const s = m.section(form.TableSection, 'relay', _('内网服务'),
			_('Socat 或反向代理重新建立到内网服务的连接时，可将这段流量计入终端。填写实际 IP 和监听端口，不会开放端口。多个公网入口只需填一次。直接从路由器访问这些端口也会计入。最多 32 条规则。'));
		s.anonymous = true;
		s.addremove = true;
		s.addbtntitle = _('添加规则');

		let o = s.option(form.Flag, 'enabled', _('启用'));
		o.default = '1';
		o.rmempty = false;

		o = s.option(form.Value, 'ip', _('内网 IP 地址'));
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
					E('strong', {}, _('当前会话只能查看转发规则。')),
					E('span', {}, _('如果刚升级 WRTFlow，请重新登录 LuCI 以刷新权限。若仍无法编辑，请联系管理员。')),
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
