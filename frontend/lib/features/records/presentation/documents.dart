import 'package:dio/dio.dart';
import 'package:file_picker/file_picker.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../application/records_controllers.dart';
import 'record_specs.dart';

/// Content type the media service accepts for a picked file (backend internal/media sniffs it again).
String contentTypeOf(String? ext) => switch (ext?.toLowerCase()) {
  'pdf' => 'application/pdf',
  'png' => 'image/png',
  'jpg' || 'jpeg' => 'image/jpeg',
  'webp' => 'image/webp',
  'heic' => 'image/heic',
  'doc' => 'application/msword',
  'docx' => 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
  'xls' => 'application/vnd.ms-excel',
  'xlsx' => 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
  'csv' => 'text/csv',
  'txt' => 'text/plain',
  _ => 'application/octet-stream',
};

RecordSpecs _specs(BuildContext context, WidgetRef ref) =>
    RecordSpecs(ref, AppLocalizations.of(context), Localizations.localeOf(context).languageCode);

/// Documents vault upload (TODO 29): pick a file, fill title/type/dates, then the kit media flow (presigned PUT,
/// complete) and POST /v1/documents. Needs the network.
Future<void> uploadDocument(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final picked = await FilePicker.platform.pickFiles(withData: true);
  final f = picked?.files.single;
  if (f == null || !context.mounted) return;
  final body = await showRecordForm(
    context,
    title: l.uploadDocument,
    fields: _specs(context, ref).document(),
    initial: null,
    keyPrefix: 'document',
  );
  if (body == null || !context.mounted) return;
  final dio = ref.read(dioProvider);
  final type = contentTypeOf(f.extension);
  final messenger = ScaffoldMessenger.of(context);
  messenger.showSnackBar(SnackBar(content: Text(l.uploading)));
  try {
    final init = await dio.post<Map<String, dynamic>>(
      '/v1/media/uploads',
      data: {'filename': f.name, 'content_type': type, 'size': f.size},
    );
    final m = init.data!;
    await Dio().put<void>(
      m['upload_url'] as String, // plain Dio: no Authorization header (would break the storage signature)
      data: f.bytes ?? f.readStream,
      options: Options(headers: {'Content-Type': type, Headers.contentLengthHeader: f.size}),
    );
    await dio.post<void>('/v1/media/${m['id']}/complete');
    await ref.read(entityApiProvider).create('/v1/documents', {...body, 'media_id': m['id']});
    messenger.hideCurrentSnackBar();
    messenger.showSnackBar(SnackBar(content: Text(l.saved)));
  } catch (e) {
    messenger.hideCurrentSnackBar();
    if (context.mounted) showError(context, ApiException.from(e).message);
  }
  await ref.read(recordListProvider('/v1/documents').notifier).refresh();
}

/// A document: open its file (signed URL from GET /v1/documents/:id/file), edit, delete.
Future<void> openDocument(BuildContext context, WidgetRef ref, Map<String, dynamic> doc) async {
  final l = AppLocalizations.of(context);
  final file = doc['file'] as Map? ?? const {};
  final row = ApiRow(doc);
  await showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    builder: (sc) => SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          ListTile(
            title: Text(row.s('title')),
            subtitle: Text(
              [
                if (file['name'] != null) '${file['name']}',
                if (file['size_bytes'] is num) '${((file['size_bytes'] as num) / 1024).ceil()} KB',
                if (row.s('expires_on').isNotEmpty) l.expiresOn(row.s('expires_on')),
              ].join(' · '),
            ),
          ),
          ListTile(
            key: const Key('document-open'),
            leading: const Icon(Icons.open_in_new),
            title: Text(l.openFile),
            onTap: () async {
              Navigator.of(sc).pop();
              try {
                final m = await ref.read(entityApiProvider).get('/v1/documents/${row.id}/file');
                final url = m['url'] as String?;
                if (url != null) await launchUrl(Uri.parse(url), mode: LaunchMode.externalApplication);
              } catch (e) {
                if (context.mounted) showError(context, ApiException.from(e).message);
              }
            },
          ),
          if (ref.read(canProvider('documents.edit')))
            ListTile(
              key: const Key('document-edit'),
              leading: const Icon(Icons.edit_outlined),
              title: Text(l.edit),
              onTap: () async {
                Navigator.of(sc).pop();
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/documents',
                  title: l.edit,
                  row: row,
                  fields: _specs(context, ref).document(),
                  canDelete: ref.read(canProvider('documents.delete')),
                  keyPrefix: 'document',
                );
                if (ok) await ref.read(recordListProvider('/v1/documents').notifier).refresh();
              },
            ),
          const SizedBox(height: Tokens.sm),
        ],
      ),
    ),
  );
}

/// An inspection: its details (edit) and structured findings (TODO 29), each with severity, due date,
/// corrective task and closed state. A router route (`/settings/records/inspection/:id`, M10c-B11): opened by id
/// (a link, a notification) it loads the inspection itself; [row] skips that first load.
class InspectionPage extends ConsumerStatefulWidget {
  const InspectionPage({super.key, required this.id, this.row, this.onChanged});
  final String id;
  final ApiRow? row;
  final VoidCallback? onChanged;

  @override
  ConsumerState<InspectionPage> createState() => _InspectionPageState();
}

class _InspectionPageState extends ConsumerState<InspectionPage> {
  late ApiRow? _loaded = widget.row;
  Object? _error;
  ApiRow get _row => _loaded!;

  String get _findings => '/v1/inspection-findings?filter[inspection_id]=${widget.id}';

  @override
  void initState() {
    super.initState();
    if (_loaded == null) _load();
  }

  Future<void> _load() async {
    try {
      final r = ApiRow(await ref.read(entityApiProvider).get('/v1/inspections/${widget.id}'));
      if (!mounted) return;
      setState(() {
        _loaded = r;
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _editInspection() async {
    final l = AppLocalizations.of(context);
    final ok = await editEntity(
      context,
      ref,
      base: '/v1/inspections',
      title: l.edit,
      row: _row,
      fields: _specs(context, ref).inspection(),
      canDelete: ref.read(canProvider('compliance.delete')),
      keyPrefix: 'inspections',
      offline: true,
    );
    if (!ok || !mounted) return;
    widget.onChanged?.call();
    try {
      _loaded = ApiRow(await ref.read(entityApiProvider).get('/v1/inspections/${_row.id}'));
      setState(() {});
    } catch (e) {
      if (ApiException.from(e).status == 404 && mounted) Navigator.of(context).pop(); // deleted
    }
  }

  Future<void> _editFinding(ApiRow? r) async {
    final l = AppLocalizations.of(context);
    final ok = await editEntity(
      context,
      ref,
      base: '/v1/inspection-findings',
      title: r == null ? l.addFinding : l.edit,
      row: r,
      fixed: {'inspection_id': _row.id},
      fields: _specs(context, ref).finding(),
      canDelete: ref.read(canProvider('compliance.delete')),
      keyPrefix: 'finding',
      offline: true,
    );
    if (ok) await ref.read(entityListProvider(_findings).notifier).refresh();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final sp = _specs(context, ref);
    final canEdit = ref.watch(canProvider('compliance.edit'));
    if (_loaded == null) {
      return Scaffold(
        appBar: AppBar(title: Text(l.inspection)),
        body: Center(
          child: _error == null
              ? const CircularProgressIndicator()
              : Padding(
                  padding: const EdgeInsets.all(Tokens.lg),
                  child: Text(ApiException.from(_error!).message, textAlign: TextAlign.center),
                ),
        ),
      );
    }
    return Scaffold(
      appBar: AppBar(
        title: Text(l.inspection),
        actions: [
          if (canEdit)
            IconButton(
              key: const Key('inspection-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: _editInspection,
            ),
        ],
      ),
      floatingActionButton: ref.watch(canProvider('compliance.create'))
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('finding-add'),
              onPressed: () => _editFinding(null),
              icon: const Icon(Icons.add),
              label: Text(l.addFinding),
            )
          : null,
      body: EntityList(
        path: _findings,
        header: Card(
          child: ListTile(
            title: Text('${_row.s('date')} · ${_row.s('authority')}'),
            subtitle: Text(
              [
                _row.json['closed'] == true ? l.closedLabel : l.openLabel,
                if (_row.s('findings').isNotEmpty) _row.s('findings'),
              ].join('\n'),
            ),
          ),
        ),
        empty: Padding(
          padding: const EdgeInsets.all(Tokens.lg),
          child: Text(l.noFindings, textAlign: TextAlign.center),
        ),
        item: (c, r) => Card(
          child: ListTile(
            key: Key('finding-${r.id}'),
            leading: Icon(r.json['closed'] == true ? Icons.check_circle_outline : Icons.error_outline),
            title: Text(r.s('description'), maxLines: 2, overflow: TextOverflow.ellipsis),
            subtitle: Text(
              [
                sp.findingLabel(r.s('severity').isEmpty ? 'minor' : r.s('severity')),
                if (r.s('clause').isNotEmpty) r.s('clause'),
                if (r.s('due_date').isNotEmpty) l.dueOn(r.s('due_date')),
                if (r.s('corrective_status').isNotEmpty) l.taskStatusIs(r.s('corrective_status')),
              ].join(' · '),
            ),
            onTap: canEdit ? () => _editFinding(r) : null,
          ),
        ),
      ),
    );
  }
}
