import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/theme/app_theme.dart';
import '../../core/network/api_client.dart';
import '../../core/network/api_exception.dart';
import '../../core/push/push.dart';
import '../../l10n/gen/app_localizations.dart';
import '../../shared/widgets/paged_list_view.dart';

/// The member's notification choices (GET/PUT /v1/me/notifications). Keys match push.Kinds on the server.
class NotifyPrefs {
  const NotifyPrefs({required this.alerts, required this.digest, required this.tasks, required this.serverOn});
  final bool alerts, digest, tasks, serverOn;

  factory NotifyPrefs.fromJson(Map<String, dynamic> j) => NotifyPrefs(
    alerts: j['alerts'] as bool? ?? true,
    digest: j['digest'] as bool? ?? true,
    tasks: j['tasks'] as bool? ?? true,
    serverOn: j['push_enabled'] as bool? ?? false,
  );
}

class NotifyPrefsNotifier extends AsyncNotifier<NotifyPrefs> {
  @override
  Future<NotifyPrefs> build() async {
    final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/me/notifications');
    return NotifyPrefs.fromJson(r.data!);
  }

  Future<void> set(String key, bool on) async {
    try {
      final r = await ref.read(dioProvider).put<Map<String, dynamic>>('/v1/me/notifications', data: {key: on});
      state = AsyncData(NotifyPrefs.fromJson(r.data!));
    } catch (e) {
      throw ApiException.from(e);
    }
  }
}

final notifyPrefsProvider = AsyncNotifierProvider.autoDispose<NotifyPrefsNotifier, NotifyPrefs>(
  NotifyPrefsNotifier.new,
);

class NotificationsPage extends ConsumerWidget {
  const NotificationsPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final prefs = ref.watch(notifyPrefsProvider);
    final registered = ref.watch(pushControllerProvider) != null;
    Future<void> toggle(String key, bool on) async {
      try {
        await ref.read(notifyPrefsProvider.notifier).set(key, on);
      } on ApiException catch (e) {
        if (context.mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.message)));
      }
    }

    return Scaffold(
      appBar: AppBar(title: Text(AppLocalizations.of(context).notifications)),
      body: ContentWidth(
        child: prefs.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => Center(child: Text(ApiException.from(e).message)),
          data: (p) => ListView(
            padding: const EdgeInsets.symmetric(vertical: Tokens.sm),
            children: [
              if (!p.serverOn || !registered)
                Card(
                  key: const Key('push-status'),
                  margin: const EdgeInsets.all(Tokens.md),
                  child: ListTile(
                    leading: const Icon(Icons.notifications_off_outlined),
                    title: Text(
                      !p.serverOn
                          ? 'Phone notifications are not switched on for this service yet'
                          : 'This device is not receiving notifications',
                    ),
                    subtitle: Text(
                      !p.serverOn
                          ? 'Your choices are saved and apply once they are. Alerts still show in Insights.'
                          : 'Allow notifications for the app in your phone settings, then open the app again.',
                    ),
                  ),
                ),
              SwitchListTile(
                key: const Key('notify-alerts'),
                secondary: const Icon(Icons.warning_amber_outlined),
                title: Text(AppLocalizations.of(context).alerts),
                subtitle: Text(AppLocalizations.of(context).notifAlertsSub),
                value: p.alerts,
                onChanged: (v) => toggle('alerts', v),
              ),
              SwitchListTile(
                key: const Key('notify-digest'),
                secondary: const Icon(Icons.wb_sunny_outlined),
                title: Text(AppLocalizations.of(context).notifMorning),
                subtitle: Text(AppLocalizations.of(context).notifMorningSub),
                value: p.digest,
                onChanged: (v) => toggle('digest', v),
              ),
              SwitchListTile(
                key: const Key('notify-tasks'),
                secondary: const Icon(Icons.swap_horiz),
                title: Text(AppLocalizations.of(context).notifMoved),
                subtitle: Text(AppLocalizations.of(context).notifMovedSub),
                value: p.tasks,
                onChanged: (v) => toggle('tasks', v),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
