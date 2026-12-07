import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/mini_chart.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import 'asset_specs.dart';
import 'device_controls.dart';

final _deviceProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(entityApiProvider).get('/v1/devices/$id'),
);

final _interlocksProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>((ref, id) async {
  final r = await ref.read(entityApiProvider).get('/v1/interlocks', {'device_id': id});
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

/// Shows a new device token or ingest key once, with copy.
Future<void> showSecretOnce(BuildContext context, String token) {
  final l = AppLocalizations.of(context);
  return showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dc) => AlertDialog(
      title: Text(l.sensorTokenTitle),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [Text(l.sensorTokenBody), const SizedBox(height: Tokens.sm), SelectableText(token, key: const Key('secret-token'))],
      ),
      actions: [
        TextButton(onPressed: () => Clipboard.setData(ClipboardData(text: token)), child: Text(l.copy)),
        FilledButton(key: const Key('secret-done'), onPressed: () => Navigator.of(dc).pop(), child: Text(l.done)),
      ],
    ),
  );
}

/// A sensor or controller (TODO 28/30/31): health, metrics (latest value; tap for the chart), alert bounds per
/// metric, edit, disable/enable, new token, delete; for controllers: commands, interlocks (add/edit/delete) and
/// the command history.
class DevicePage extends ConsumerWidget {
  const DevicePage({super.key, required this.deviceId});
  final String deviceId;

  String get _history => '/v1/commands?filter[device_id]=$deviceId';

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final d = ref.watch(_deviceProvider(deviceId));
    final canEdit = ref.watch(canProvider('sensors.edit'));
    final api = ref.read(entityApiProvider);
    final sp = AssetSpecs(ref, l, Localizations.localeOf(context).languageCode);
    void reload() => ref.invalidate(_deviceProvider(deviceId));

    Future<void> act(String a, Map<String, dynamic> x) async {
      final row = ApiRow(x);
      try {
        switch (a) {
          case 'edit':
            if (await editEntity(context, ref, base: '/v1/devices', title: l.edit, row: row, fields: sp.device((row.json['model'] as Map?)?['transport'] as String?), keyPrefix: 'device')) {
              reload();
            }
          case 'disable' || 'enable':
            await api.patch('/v1/devices/$deviceId', row.version, {'status': a == 'disable' ? 'disabled' : 'active'});
            reload();
          case 'token':
            final ok = await _confirm(context, l.newTokenQ, l.newTokenBody);
            if (!ok) return;
            final r = await api.post('/v1/devices/$deviceId/token', const {});
            if (context.mounted && r['token'] is String) await showSecretOnce(context, r['token'] as String);
            reload();
          case 'delete':
            if (!await _confirm(context, l.deleteRecordQ, l.deleteDeviceBody)) return;
            await api.delete('/v1/devices/$deviceId');
            if (context.mounted) Navigator.of(context).maybePop();
        }
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
    }

    Future<void> bounds(Map<String, dynamic> x, Map<String, dynamic> m) async {
      final body = await showRecordForm(
        context,
        title: l.alertBoundsFor(m['name'] as String? ?? ''),
        initial: {'min': m['alert_min'], 'max': m['alert_max']},
        fields: [
          FieldSpec('min', l.alertMin, FieldKind.number, min: -1e12),
          FieldSpec('max', l.alertMax, FieldKind.number, min: -1e12),
        ],
        keyPrefix: 'bounds',
      );
      if (body == null || body.isEmpty || !context.mounted) return;
      try {
        await api.patch('/v1/devices/$deviceId', ApiRow(x).version, {
          'alerts': {
            m['metric_key']: {
              'min': body.containsKey('min') ? body['min'] : m['alert_min'],
              'max': body.containsKey('max') ? body['max'] : m['alert_max'],
            },
          },
        });
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      reload();
    }

    return Scaffold(
      appBar: AppBar(
        title: Text(d.value?['name'] as String? ?? l.sensors, overflow: TextOverflow.ellipsis),
        actions: [
          if (d.hasValue && canEdit)
            PopupMenuButton<String>(
              key: const Key('device-menu'),
              onSelected: (a) => act(a, d.value!),
              itemBuilder: (_) => [
                PopupMenuItem(value: 'edit', child: Text(l.edit)),
                if (d.value!['status'] == 'active')
                  PopupMenuItem(key: const Key('device-disable'), value: 'disable', child: Text(l.disableDevice))
                else
                  PopupMenuItem(key: const Key('device-enable'), value: 'enable', child: Text(l.enableDevice)),
                PopupMenuItem(key: const Key('device-token'), value: 'token', child: Text(l.newToken)),
                if (ref.read(canProvider('sensors.delete')))
                  PopupMenuItem(key: const Key('device-delete'), value: 'delete', child: Text(l.delete)),
              ],
            ),
        ],
      ),
      body: d.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
        data: (x) {
          final meters = (x['meters'] as List? ?? const []).cast<Map<String, dynamic>>();
          final model = x['model'] as Map? ?? const {};
          final actuator = model['actuator'] == true;
          final history = actuator && ref.watch(canProvider('automation.view'));
          final header = Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Card(
                  child: ListTile(
                    leading: Icon(x['status'] == 'disabled' ? Icons.sensors_off_outlined : Icons.sensors),
                    title: Text('${model['vendor'] ?? ''} · ${model['model'] ?? ''}'),
                    subtitle: Text(
                      [
                        '${x['ext_id'] ?? ''}',
                        if (x['status'] == 'disabled') l.disabledLabel,
                        if (x['battery'] != null) l.battery(MiniChart.fmt(x['battery'] as num)),
                        if (x['last_seen'] != null) l.lastSeen('${x['last_seen']}'.substring(0, 16).replaceFirst('T', ' ')),
                      ].join(' · '),
                    ),
                  ),
                ),
                for (final m in meters)
                  Card(
                    child: ListTile(
                      key: Key('device-metric-${m['metric_key']}'),
                      title: Text(m['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                      subtitle: Text(
                        [
                          '${MiniChart.fmt(m['last_value'] as num?)} ${m['unit'] ?? ''}',
                          if (m['alert_min'] != null) l.alertBelow(MiniChart.fmt(m['alert_min'] as num)),
                          if (m['alert_max'] != null) l.alertAbove(MiniChart.fmt(m['alert_max'] as num)),
                          if (m['alert_min'] == null && m['alert_max'] == null) l.noAlertBounds,
                        ].join(' · '),
                      ),
                      trailing: canEdit
                          ? IconButton(
                              key: Key('device-bounds-${m['metric_key']}'),
                              tooltip: l.alertBounds,
                              icon: const Icon(Icons.tune),
                              onPressed: () => bounds(x, m),
                            )
                          : const Icon(Icons.chevron_right),
                      onTap: () => context.push('/settings/assets/meter/${m['id']}'),
                    ),
                  ),
                if (actuator) DeviceControls(deviceId),
                if (history) _Interlocks(deviceId: deviceId, sp: sp),
                if (history) ListTile(title: Text(l.commandHistory, style: Theme.of(context).textTheme.titleSmall)),
              ],
            );
          if (!history) {
            return ContentWidth(child: ListView(padding: const EdgeInsets.only(bottom: 96), children: [header]));
          }
          return EntityList(
            path: _history,
            header: header,
            empty: const SizedBox.shrink(),
            item: (c, r) => ListTile(
              key: Key('history-${r.id}'),
              dense: true,
              leading: const Icon(Icons.history),
              title: Text('${r.s('command')} · ${r.s('status')}'),
              subtitle: Text(
                [
                  r.s('requested_at').length >= 16 ? r.s('requested_at').substring(0, 16).replaceFirst('T', ' ') : '',
                  r.s('source'),
                  if (r.s('interlock_name').isNotEmpty) r.s('interlock_name'),
                ].where((s) => s.isNotEmpty).join(' · '),
              ),
            ),
          );
        },
      ),
    );
  }
}

class _Interlocks extends ConsumerWidget {
  const _Interlocks({required this.deviceId, required this.sp});
  final String deviceId;
  final AssetSpecs sp;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final items = ref.watch(_interlocksProvider(deviceId)).value ?? const [];
    final canCreate = ref.watch(canProvider('automation.create'));
    final canEdit = ref.watch(canProvider('automation.edit'));
    Future<void> edit(Map<String, dynamic>? x) async {
      if (await editEntity(
        context,
        ref,
        base: '/v1/interlocks',
        title: x == null ? l.addInterlock : l.edit,
        row: x == null ? null : ApiRow(x),
        fixed: {'device_id': deviceId, 'active': true},
        fields: sp.interlock(deviceId),
        canDelete: ref.read(canProvider('automation.delete')),
        keyPrefix: 'interlock',
      )) {
        ref.invalidate(_interlocksProvider(deviceId));
      }
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        ListTile(
          title: Text(l.interlocks, style: Theme.of(context).textTheme.titleSmall),
          subtitle: Text(l.interlocksHelp),
          trailing: canCreate
              ? IconButton(
                  key: const Key('interlock-add'),
                  tooltip: l.addInterlock,
                  icon: const Icon(Icons.add),
                  onPressed: () => edit(null),
                )
              : null,
        ),
        for (final x in items)
          Card(
            child: ListTile(
              key: Key('interlock-${x['name']}'),
              leading: Icon(x['kind'] == 'stop' ? Icons.stop_circle_outlined : Icons.block),
              title: Text(x['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
              subtitle: Text(
                '${(x['meter'] as Map?)?['name'] ?? ''} ${x['op'] == 'below' ? '<' : '>'} ${MiniChart.fmt(x['value'] as num?)}'
                '${x['active'] == false ? ' · ${l.disabledLabel}' : ''}',
              ),
              onTap: canEdit ? () => edit(x) : null,
            ),
          ),
      ],
    );
  }
}

Future<bool> _confirm(BuildContext context, String title, String body) async =>
    await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text(title),
        content: Text(body),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(AppLocalizations.of(dc).cancel)),
          FilledButton(key: const Key('confirm-yes'), onPressed: () => Navigator.of(dc).pop(true), child: Text(AppLocalizations.of(dc).ok)),
        ],
      ),
    ) ==
    true;
