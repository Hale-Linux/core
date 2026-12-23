// Put the windows of this screen next to each other, the one in use first.
(function () {
    const active = workspace.activeWindow;
    const screen = active ? active.output : workspace.activeScreen;
    const desktop = workspace.currentDesktop;
    const area = workspace.clientArea(KWin.PlacementArea, screen, desktop);
    const windows = workspace.stackingOrder.filter(w => w.normalWindow && !w.minimized && w.resizeable && w.output === screen
        && (w.onAllDesktops || w.desktops.indexOf(desktop) >= 0)).reverse().slice(0, 4);
    const width = Math.floor(area.width / Math.max(windows.length, 1));
    windows.forEach((w, i) => {
        w.fullScreen = false;
        w.setMaximize(false, false);
        w.tile = null;
        w.frameGeometry = {x: area.x + i * width, y: area.y, width: i === windows.length - 1 ? area.width - i * width : width, height: area.height};
    });
})();
