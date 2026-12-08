import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import 'asset_specs.dart';
import 'device_page.dart';

final _keysProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>((ref) async {
  final r = await ref.read(entityApiProvider).get('/v1/ingest-keys');
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

/// Ingest keys (TODO 30): one per network-server webhook (ChirpStack / TTN). The key is shown once on create;
/// downlink settings let valve/pump commands go back through that network. The downlink token is write-only.
class IngestKeysPage extends ConsumerWidget {
  const IngestKeysPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final keys = ref.watch(_keysProvider);
    final sp = AssetSpecs(ref, l, Localizations.localeOf(context).languageCode);
    final api = ref.read(entityApiProvider);

    Future<void> create() async {
      final body = await showRecordForm(context, title: l.addIngestKey, fields: sp.ingestKey(), keyPrefix: 'key');
      if (body == null || !context.mounted) return;
      try {
        final r = await api.post('/v1/ingest-keys', body);
        if (context.mounted && r['token'] is String) await showSecretOnce(context, r['token'] as String);
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      ref.invalidate(_keysProvider);
    }

    Future<void> edit(Map<String, dynamic> k) async {
      final body = await showRecordForm(
        context,
        title: l.edit,
        fields: sp.ingestKey(),
        initial: k,
        canDelete: ref.read(canProvider('sensors.delete')),
        keyPrefix: 'key',
      );
      if (body == null || body.isEmpty || !context.mounted) return;
      try {
        if (body['_delete'] == true) {
          await api.delete('/v1/ingest-keys/${k['id']}');
        } else {
          await api.patch('/v1/ingest-keys/${k['id']}', 0, body);
        }
      } catch (e) {
        if (context.mounted) showError(context, ApiException.from(e).message);
      }
      ref.invalidate(_keysProvider);
    }

    return Scaffold(
      appBar: AppBar(title: Text(l.ingestKeys)),
      floatingActionButton: ref.watch(canProvider('sensors.create'))
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('key-add'),
              onPressed: create,
              icon: const Icon(Icons.key),
              label: Text(l.addIngestKey),
            )
          : null,
      body: ContentWidth(
        child: keys.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
          data: (items) => items.isEmpty
              ? EmptyState(icon: Icons.key_off_outlined, title: l.noIngestKeys)
              : ListView(
                  padding: const EdgeInsets.only(bottom: 96),
                  children: [
                    for (final k in items)
                      Card(
                        child: ListTile(
                          key: Key('key-${k['name']}'),
                          leading: const Icon(Icons.key),
                          title: Text(k['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                          subtitle: Text(
                            [
                              if (k['network'] != null) '${k['network']}',
                              if (k['downlink_url'] != null) l.downlinkOn,
                              if (k['last_used_at'] != null) l.lastUsed('${k['last_used_at']}'.substring(0, 10)),
                            ].join(' · '),
                          ),
                          onTap: ref.watch(canProvider('sensors.edit')) ? () => edit(k) : null,
                        ),
                      ),
                  ],
                ),
        ),
      ),
    );
  }
}
