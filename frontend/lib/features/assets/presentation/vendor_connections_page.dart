import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';

final _connsProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>((ref) async {
  final r = await ref.read(entityApiProvider).get('/v1/vendor-connections');
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

/// `power = data.pump.kw` lines ⇄ the API's value_paths map.
String pathsToText(Object? m) =>
    m is Map ? (m.entries.map((e) => '${e.key} = ${e.value}').toList()..sort()).join('\n') : '';

Map<String, String> textToPaths(String s) => {
  for (final line in s.split('\n'))
    if (line.contains('=')) line.substring(0, line.indexOf('=')).trim(): line.substring(line.indexOf('=') + 1).trim(),
};

/// Vendor clouds (TODO 30/31): solar inverters and pump starters whose data sits in the vendor's cloud. The
/// server polls each device's reading path and maps JSON paths to the model's metrics; pump starters take
/// commands through the command path. The API token is write-only.
class VendorConnectionsPage extends ConsumerWidget {
  const VendorConnectionsPage({super.key});

  List<FieldSpec> _fields(AppLocalizations l) => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('base_url', l.vendorBaseUrl, FieldKind.text, required: true, helper: l.vendorBaseUrlHelp),
    FieldSpec('auth_header', l.vendorAuthHeader, FieldKind.text),
    FieldSpec('auth_prefix', l.vendorAuthPrefix, FieldKind.text),
    FieldSpec('token', l.vendorToken, FieldKind.text, helper: l.vendorTokenHelp),
    FieldSpec('read_path', l.vendorReadPath, FieldKind.text, required: true, helper: l.vendorReadPathHelp('{ext_id}')),
    FieldSpec('value_paths_text', l.vendorValues, FieldKind.multiline, required: true, helper: l.vendorValuesHelp),
    FieldSpec('ts_path', l.vendorTimePath, FieldKind.text),
    FieldSpec('command_path', l.vendorCommandPath, FieldKind.text),
    FieldSpec(
      'command_method',
      l.vendorCommandMethod,
      FieldKind.choice,
      options: const [('POST', 'POST'), ('PUT', 'PUT')],
    ),
    FieldSpec(
      'command_body',
      l.vendorCommandBody,
      FieldKind.multiline,
      helper: l.vendorCommandBodyHelp('{command} {minutes} {state} {ext_id}'),
    ),
    FieldSpec('poll_minutes', l.vendorPollMinutes, FieldKind.integer, min: 1, max: 1440),
    FieldSpec('active', l.activeLabel, FieldKind.toggle),
  ];

  static Map<String, dynamic> _toApi(Map<String, dynamic> body) {
    final b = {...body};
    if (b.containsKey('value_paths_text')) {
      b['value_paths'] = textToPaths(b.remove('value_paths_text') as String? ?? '');
    }
    if (b.containsKey('token') && b['token'] == null) b.remove('token'); // empty field = keep the saved token
    if (b.containsKey('command_path') && b['command_path'] == null) b['command_path'] = '';
    return b;
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final conns = ref.watch(_connsProvider);
    final api = ref.read(entityApiProvider);

    Future<void> create() async {
      final body = await showRecordForm(context, title: l.addVendorConnection, fields: _fields(l), keyPrefix: 'vendor');
      if (body == null || !context.mounted) return;
      try {
        await api.post('/v1/vendor-connections', _toApi(body));
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      ref.invalidate(_connsProvider);
    }

    Future<void> edit(Map<String, dynamic> c) async {
      final body = await showRecordForm(
        context,
        title: l.edit,
        fields: _fields(l),
        initial: {...c, 'value_paths_text': pathsToText(c['value_paths'])},
        canDelete: ref.read(canProvider('sensors.delete')),
        keyPrefix: 'vendor',
      );
      if (body == null || body.isEmpty || !context.mounted) return;
      try {
        if (body['_delete'] == true) {
          await api.delete('/v1/vendor-connections/${c['id']}');
        } else {
          await api.patch('/v1/vendor-connections/${c['id']}', c['version'] as int? ?? 1, _toApi(body));
        }
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      ref.invalidate(_connsProvider);
    }

    Future<void> poll(Map<String, dynamic> c) async {
      try {
        final r = await api.post('/v1/vendor-connections/${c['id']}/poll', const {});
        final items = (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
        if (!context.mounted) return;
        await showDialog<void>(
          context: context,
          builder: (ctx) => AlertDialog(
            title: Text(l.vendorPolled(items.where((x) => x['ok'] == true).length, items.length)),
            content: SizedBox(
              width: 420,
              child: ListView(
                shrinkWrap: true,
                children: [
                  for (final x in items)
                    ListTile(
                      dense: true,
                      leading: Icon(x['ok'] == true ? Icons.check_circle_outline : Icons.error_outline),
                      title: Text(x['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                      subtitle: Text(
                        x['ok'] == true
                            ? (x['values'] as Map? ?? const {}).entries.map((e) => '${e.key} ${e.value}').join(' · ')
                            : '${x['error'] ?? ''}',
                      ),
                    ),
                ],
              ),
            ),
            actions: [TextButton(onPressed: () => Navigator.pop(ctx), child: Text(l.close))],
          ),
        );
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      ref.invalidate(_connsProvider);
    }

    final canEdit = ref.watch(canProvider('sensors.edit'));
    return Scaffold(
      appBar: AppBar(title: Text(l.vendorConnections)),
      floatingActionButton: ref.watch(canProvider('sensors.create'))
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('vendor-add'),
              onPressed: create,
              icon: const Icon(Icons.cloud_sync_outlined),
              label: Text(l.addVendorConnection),
            )
          : null,
      body: ContentWidth(
        child: conns.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
          data: (items) => items.isEmpty
              ? EmptyState(icon: Icons.cloud_queue, title: l.noVendorConnections, message: l.vendorHelp)
              : ListView(
                  padding: const EdgeInsets.only(bottom: 96),
                  children: [
                    for (final c in items)
                      Card(
                        child: ListTile(
                          key: Key('vendor-${c['name']}'),
                          leading: Icon(switch (c['last_status']) {
                            'ok' => Icons.cloud_done_outlined,
                            'failed' => Icons.cloud_off_outlined,
                            _ => Icons.cloud_queue,
                          }),
                          title: Text(c['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                          subtitle: Text(
                            [
                              l.vendorDevices(c['devices'] as int? ?? 0),
                              if (c['active'] == false) l.disabledLabel,
                              if (c['last_error'] != null) '${c['last_error']}',
                            ].join(' · '),
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: canEdit
                              ? IconButton(
                                  key: Key('vendor-poll-${c['name']}'),
                                  tooltip: l.vendorPollNow,
                                  icon: const Icon(Icons.sync),
                                  onPressed: () => poll(c),
                                )
                              : null,
                          onTap: canEdit ? () => edit(c) : null,
                        ),
                      ),
                  ],
                ),
        ),
      ),
    );
  }
}
