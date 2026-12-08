import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/config/env.dart';
import '../../../core/network/api_exception.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../data/admin_repository.dart';

/// Admin → Legal pages: the operator and contact details the public privacy policy and terms are rendered with
/// (backend internal/legal). A blank detail shows on the page as a yellow FILL-IN, so the count of blanks here is what
/// is left before publishing. Support can read; only a super admin can save. Staff-only, English-only.
class LegalTab extends ConsumerStatefulWidget {
  const LegalTab({super.key, required this.canEdit});
  final bool canEdit;
  @override
  ConsumerState<LegalTab> createState() => _LegalTabState();
}

/// Label, help and lines per key (the server's list decides which keys exist).
const legalLabels = <String, (String, String, int)>{
  'operator_name': ('Operator: legal name', 'The company or person running the app, as registered', 1),
  'operator_address': ('Operator: registered address', 'Full postal address in India', 2),
  'privacy_email': ('Privacy contact email', 'Where people send privacy and deletion requests', 1),
  'support_email': ('Support email', 'Shown in the terms as the contact', 1),
  'host_provider': ('Server host', 'The company hosting the servers in India', 1),
  'messaging_providers': ('Email / SMS providers', 'Who sends sign-in codes and messages', 1),
  'grievance_name': ('Grievance Officer: name', 'Required by the DPDP Act; published on the privacy page', 1),
  'grievance_email': ('Grievance Officer: email', '', 1),
  'grievance_address': ('Grievance Officer: postal address', '', 2),
  'prices_terms': ('Prices and payment terms', 'Free, or prices, billing period, how to pay, refunds, GST', 4),
  'liability_cap': ('Liability cap when nothing was paid', 'For example ₹5,000', 1),
  'jurisdiction_city': ('Courts: city', 'City whose courts have jurisdiction', 1),
};

class _LegalTabState extends ConsumerState<LegalTab> {
  Map<String, dynamic>? _data;
  Object? _error;
  bool _saving = false;
  final _c = <String, TextEditingController>{};
  final _errors = <String, String>{};

  AdminRepository get _repo => ref.read(adminRepositoryProvider);

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    for (final c in _c.values) {
      c.dispose();
    }
    super.dispose();
  }

  void _take(Map<String, dynamic> d) {
    final values = ((d['values'] as Map?) ?? const {}).cast<String, dynamic>();
    for (final f in (d['fields'] as List? ?? const [])) {
      final k = (f as Map)['key'] as String;
      _c.putIfAbsent(k, TextEditingController.new).text = '${values[k] ?? ''}';
    }
    _data = d;
  }

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final d = await _repo.legal();
      if (mounted) setState(() => _take(d));
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _save() async {
    final values = ((_data!['values'] as Map?) ?? const {}).cast<String, dynamic>();
    final changes = <String, String?>{
      for (final e in _c.entries)
        if (e.value.text.trim() != '${values[e.key] ?? ''}')
          e.key: e.value.text.trim().isEmpty ? null : e.value.text.trim(),
    };
    final messenger = ScaffoldMessenger.of(context);
    if (changes.isEmpty) {
      messenger.showSnackBar(const SnackBar(content: Text('Nothing changed')));
      return;
    }
    setState(() {
      _saving = true;
      _errors.clear();
    });
    try {
      final d = await _repo.saveLegal(changes, (_data!['version'] as num).toInt());
      if (!mounted) return;
      setState(() => _take(d));
      messenger.showSnackBar(const SnackBar(content: Text('Saved: the pages show it within 5 minutes')));
    } catch (e) {
      final x = ApiException.from(e);
      if (mounted) {
        setState(() => _errors.addAll(x.fields));
        messenger.showSnackBar(
          SnackBar(content: Text(x.code == 'conflict' ? 'Changed by someone else: reloaded' : x.message)),
        );
        if (x.code == 'conflict') await _load();
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_error != null) return ErrorState(message: ApiException.from(_error!).message, onRetry: _load);
    final d = _data;
    if (d == null) return const Center(child: CircularProgressIndicator());
    final fields = [for (final f in d['fields'] as List) (f as Map).cast<String, dynamic>()];
    final missing = (d['missing'] as List? ?? const []).length;
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      floatingActionButton: widget.canEdit
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('legal-save'),
              onPressed: _saving ? null : _save,
              icon: const Icon(Icons.save_outlined),
              label: const Text('Save'),
            )
          : null,
      body: ContentWidth(
        child: ListView(
          key: const Key('legal-list'),
          padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
          children: [
            Card(
              color: missing == 0 ? scheme.primaryContainer : scheme.errorContainer,
              child: ListTile(
                key: const Key('legal-status'),
                leading: Icon(missing == 0 ? Icons.check_circle_outline : Icons.warning_amber_rounded),
                title: Text(
                  missing == 0
                      ? 'All ${fields.length} details filled'
                      : '$missing of ${fields.length} details still blank (shown as FILL-IN)',
                ),
                subtitle: const Text('The privacy policy and terms pages are public: have a lawyer read them.'),
              ),
            ),
            Wrap(
              spacing: Tokens.sm,
              children: [
                for (final (key, label, url) in [
                  ('legal-open-privacy', 'Open privacy policy', Env.privacyUrl),
                  ('legal-open-terms', 'Open terms', Env.termsUrl),
                ])
                  TextButton.icon(
                    key: Key(key),
                    onPressed: url.isEmpty ? null : () => launchUrl(Uri.parse(url)),
                    icon: const Icon(Icons.open_in_new),
                    label: Text(label),
                  ),
              ],
            ),
            const SizedBox(height: Tokens.sm),
            for (final f in fields)
              Padding(
                padding: const EdgeInsets.only(bottom: Tokens.md),
                child: TextField(
                  key: Key('legal-${f['key']}'),
                  controller: _c[f['key']],
                  readOnly: !widget.canEdit,
                  maxLength: (f['max'] as num?)?.toInt(),
                  minLines: 1,
                  maxLines: legalLabels[f['key']]?.$3 ?? 1,
                  keyboardType: '${f['key']}'.endsWith('_email') ? TextInputType.emailAddress : TextInputType.text,
                  decoration: InputDecoration(
                    labelText: legalLabels[f['key']]?.$1 ?? '${f['key']}',
                    helperText: [
                      if ((legalLabels[f['key']]?.$2 ?? '').isNotEmpty) legalLabels[f['key']]!.$2,
                      switch (f['pages']) {
                        'privacy' => 'Privacy policy',
                        'terms' => 'Terms',
                        _ => 'Both pages',
                      },
                    ].join(' · '),
                    helperMaxLines: 2,
                    errorText: switch (_errors[f['key']]) {
                      'invalid' => 'Not an email address',
                      'too_long' => 'Too long',
                      null => null,
                      final x => x,
                    },
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}
