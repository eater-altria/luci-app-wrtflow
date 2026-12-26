'use strict';
'require view';
'require form';

return view.extend({
	render: function() {
		const m = new form.Map('wrtflow', _('WRTFlow 转发计量'),
			_('当 Socat 或反向代理从路由器连接内网服务时，可将这段流量计入服务所在的终端。这里只设置计量范围，不会开放端口或改变转发路径。'));
		const s = m.section(form.TableSection, 'relay', _('内网服务'),
			_('填写服务的实际 IP 和监听端口。多个公网入口指向同一个服务时，只需填一次。直接从路由器访问这些端口也会计入。最多启用 32 条不同的规则。'));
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
