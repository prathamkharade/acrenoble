import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart' show rootBundle;
import 'package:flutter_web_plugins/url_strategy.dart';
import 'package:material_ui/material_ui.dart';

import 'app/session_scope.dart';
import 'core/config/env.dart';
import 'core/storage/local_cache.dart';

/// Everything that must happen before the first frame. Keep it minimal:
/// every millisecond here delays first paint (especially on web).
Future<void> bootstrap(Widget Function() app) async {
  WidgetsFlutterBinding.ensureInitialized();
  usePathUrlStrategy(); // /farm instead of /#/farm (server rewrites to index.html)

  await Future.wait([Env.load(), LocalCache.init()]);

  // Bundled Noto fonts are OFL-1.1: show their licences in Settings → About → Licences (RULES.md §15).
  LicenseRegistry.addLicense(() async* {
    for (final (pkg, file) in [('Noto Sans', 'OFL-NotoSans.txt'), ('Noto Sans Devanagari', 'OFL-NotoSansDevanagari.txt')]) {
      yield LicenseEntryWithLineBreaks([pkg], await rootBundle.loadString('assets/fonts/$file'));
    }
  });

  FlutterError.onError = (details) {
    FlutterError.presentError(details);
    // Hook crash reporting here — only if the user consented to "crash_reports".
  };
  PlatformDispatcher.instance.onError = (error, stack) {
    debugPrint('Uncaught: $error');
    return true;
  };

  runApp(SessionScope(child: app())); // a fresh provider container per signed-in session
}
