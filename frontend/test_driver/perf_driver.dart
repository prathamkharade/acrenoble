// Driver for integration_test/perf_grid_test.dart: writes the frame timing summary to build/perf/.
import 'package:integration_test/integration_test_driver.dart';

Future<void> main() => integrationDriver(
  responseDataCallback: (data) async {
    if (data != null) {
      await writeResponseData(data, testOutputFilename: 'grid_pan', destinationDirectory: 'build/perf');
    }
  },
);
