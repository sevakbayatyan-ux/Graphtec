#!/usr/bin/env python3
"""Builds internal/app/web/index.html from ui/index.src.html + RukCutter's stylesheet."""
import os
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
src = open(os.path.join(root, 'ui', 'index.src.html'), encoding='utf-8').read()
css = open(os.path.join(root, 'ui', 'rukcutter.css'), encoding='utf-8').read()
open(os.path.join(root, 'internal', 'app', 'web', 'index.html'), 'w', encoding='utf-8').write(src.replace('/*RUKCSS*/', css))
print('ui built')
