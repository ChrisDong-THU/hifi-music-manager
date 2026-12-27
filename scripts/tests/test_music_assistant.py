"""Check the plugin layout and package contents without Docker or a Go toolchain."""

import ast
import importlib.util
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from xml.etree import ElementTree

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('plugin_build', ROOT / 'music-assistant/tools/build.py')
build = importlib.util.module_from_spec(spec)
spec.loader.exec_module(build)


class PluginTests(unittest.TestCase):
    def test_layout_and_stable_domains(self):
        plugins = build.plugin_dirs()
        domains = {}
        for name, plugin in plugins.items():
            with self.subTest(plugin=name):
                if name != 'source-selector':
                    module = (plugin / 'worker/go.mod').read_text(encoding='utf-8').splitlines()[0]
                    self.assertEqual(module, 'module hifi.local/' + name)
                manifest = json.loads((plugin / 'provider/manifest.json').read_text(encoding='utf-8'))
                self.assertEqual(manifest['type'], 'plugin')
                self.assertNotIn(manifest['domain'], domains)
                domains[manifest['domain']] = name
        self.assertEqual(domains['tidal_guard'], 'network-guard')
        self.assertEqual(domains['netease_listens'], 'netease-listen-sync')
        self.assertEqual(domains['source_selector'], 'source-selector')

    def test_package_contains_only_runtime_files_and_checks(self):
        with tempfile.TemporaryDirectory() as folder:
            tmp = Path(folder)
            binary = tmp / 'worker'
            binary.write_bytes(b'test worker')
            for name, plugin in build.plugin_dirs().items():
                with self.subTest(plugin=name):
                    output = tmp / 'package.tar.gz'
                    if name == 'source-selector':
                        output = build.build(plugin, None, 'arm64', tmp)
                        self.assertEqual(output.name, 'source-selector.tar.gz')
                    else:
                        build.package(plugin, binary, output)
                    with tarfile.open(output) as archive:
                        worker = 'provider/' + name
                        expected = {
                            'provider/manifest.json', 'provider/__init__.py', 'provider/plugin.py',
                            'provider/icon.svg', 'provider/icon_dark.svg', 'provider/icon_monochrome.svg',
                            'checks.py', 'mount.sh', 'preflight.py', 'README.md',
                        }
                        if name == 'source-selector':
                            expected.add('provider/priority.py')
                        else:
                            expected.add(worker)
                            self.assertEqual(archive.extractfile(worker).read(), binary.read_bytes())
                        if name == 'network-guard':
                            expected.add('LICENSE.x-net')
                            favicon = (plugin / 'worker/web/favicon.svg').read_bytes()
                            for icon in ('provider/icon.svg', 'provider/icon_dark.svg'):
                                self.assertEqual(archive.extractfile(icon).read(), favicon)
                        self.assertCountEqual(archive.getnames(), expected)
                        for member in archive:
                            self.assertTrue(member.isfile())
                            executable = member.name in (worker, 'mount.sh')
                            self.assertEqual(member.mode, 0o755 if executable else 0o644)
                            if member.name.endswith('.py'):
                                ast.parse(archive.extractfile(member).read(), filename=member.name)
                            if member.name.endswith('.svg'):
                                svg = ElementTree.fromstring(archive.extractfile(member).read())
                                self.assertEqual(svg.tag, '{http://www.w3.org/2000/svg}svg')
                                self.assertEqual(svg.get('viewBox'), '0 0 24 24')


if __name__ == '__main__':
    unittest.main()
