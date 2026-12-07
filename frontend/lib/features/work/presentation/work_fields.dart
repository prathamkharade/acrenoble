import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../l10n/gen/app_localizations.dart';
import '../../farm/data/farm_repository.dart';
import '../data/work_repository.dart';

/// Small form pieces shared by the task, batch, stage-log and schedule forms.

String ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

String lookupLabel(Map<String, dynamic> v, String lang) =>
    ((v['labels'] as Map?)?[lang] ?? (v['labels'] as Map?)?['en'] ?? v['code'] ?? '').toString();

/// Loads a lookup list once (cached offline by [FarmRepository.lookups]).
final lookupListProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>(
  (ref, key) => ref.read(farmRepositoryProvider).lookups(key),
);

/// Catalogue rows of one kind (crop, variety), for pickers.
final catalogListProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>(
  (ref, kind) => ref.read(farmRepositoryProvider).catalog(kind),
);

/// Members a task can be assigned to (names only).
final membersProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>(
  (ref) => ref.read(workRepositoryProvider).members(),
);

class LookupDropdown extends ConsumerWidget {
  const LookupDropdown({super.key, required this.list, required this.label, required this.value, this.onChanged});
  final String list, label;
  final String? value;
  final ValueChanged<String?>? onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final lang = Localizations.localeOf(context).languageCode;
    final items = ref.watch(lookupListProvider(list)).value ?? const [];
    return DropdownButtonFormField<String>(
      isExpanded: true,
      initialValue: items.any((v) => v['id'] == value) ? value : null,
      decoration: InputDecoration(labelText: label),
      items: [
        for (final v in items)
          DropdownMenuItem(
            value: v['id'] as String,
            child: Text(lookupLabel(v, lang), overflow: TextOverflow.ellipsis),
          ),
      ],
      onChanged: onChanged,
    );
  }
}

class CatalogDropdown extends ConsumerWidget {
  const CatalogDropdown({super.key, required this.kind, required this.label, required this.value, this.onChanged});
  final String kind, label;
  final String? value;
  final ValueChanged<String?>? onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final items = ref.watch(catalogListProvider(kind)).value ?? const [];
    return DropdownButtonFormField<String>(
      isExpanded: true,
      initialValue: items.any((v) => v['id'] == value) ? value : null,
      decoration: InputDecoration(labelText: label),
      items: [
        for (final v in items)
          DropdownMenuItem(
            value: v['id'] as String,
            child: Text('${v['name'] ?? ''}', overflow: TextOverflow.ellipsis),
          ),
      ],
      onChanged: onChanged,
    );
  }
}

class MemberDropdown extends ConsumerWidget {
  const MemberDropdown({super.key, required this.value, this.onChanged});
  final String? value;
  final ValueChanged<String?>? onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final items = ref.watch(membersProvider).value ?? const [];
    return DropdownButtonFormField<String?>(
      isExpanded: true,
      initialValue: items.any((v) => v['id'] == value) ? value : null,
      decoration: InputDecoration(labelText: l.assignee),
      items: [
        DropdownMenuItem<String?>(child: Text(l.nobody)),
        for (final v in items)
          DropdownMenuItem<String?>(
            value: v['id'] as String,
            child: Text('${v['name'] ?? ''}', overflow: TextOverflow.ellipsis),
          ),
      ],
      onChanged: onChanged,
    );
  }
}

/// A date row: tap to pick, clear button when [onClear] is set.
class DateTile extends StatelessWidget {
  const DateTile({super.key, required this.label, required this.value, required this.onPick, this.onClear});
  final String label;
  final DateTime? value;
  final ValueChanged<DateTime> onPick;
  final VoidCallback? onClear;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return ListTile(
      contentPadding: EdgeInsets.zero,
      leading: const Icon(Icons.event_outlined),
      title: Text(label),
      subtitle: Text(value == null ? l.noDate : MaterialLocalizations.of(context).formatMediumDate(value!)),
      trailing: value != null && onClear != null
          ? IconButton(tooltip: l.clear, onPressed: onClear, icon: const Icon(Icons.clear))
          : null,
      onTap: () async {
        final now = DateTime.now();
        final d = await showDatePicker(
          context: context,
          initialDate: value ?? now,
          firstDate: DateTime(now.year - 30),
          lastDate: DateTime(now.year + 5),
        );
        if (d != null) onPick(d);
      },
    );
  }
}
