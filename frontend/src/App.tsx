// frontend/src/App.tsx
import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom';
import { Login } from './components/Auth/Login';
import { Register } from './components/Auth/Register';
import { Home } from './components/Home/Home';
import { About } from './components/Home/About';
import { HexagonGame } from './components/Games/Hexagon/HexagonGame';
import { MemoryGame } from './components/Games/Memonia/MemoryGame';
import { FlappyGame } from './components/Games/Flappy/FlappyGame';
import { TowerGame } from './components/Games/Towers/TowerGame';
import { HanoiTower } from './components/Games/Hanoi/HanoiTower';
import { Twenty48Game } from './components/Games/Twenty48/Twenty48Game';
import { GearsGame } from './components/Games/Gears/GearsGame';
import { CompanionGame } from './components/Games/Companion/CompanionGame';
import { LeaderboardFull } from './components/Leaderboard/LeaderboardFull';
import { Profile } from './components/Profile/Profile';
import { Shop } from './components/Shop/Shop';
import { ShopItemDetail } from './components/Shop/ShopItemDetail';
import { InventoryPage, InventoryItemDetail } from './components/Inventory';
import { ShopWithInfiniteScroll } from './components/Shop/ShopWithInfiniteScroll';
import { Subscription } from './components/Payment/Subscription';
import { AuthorsPage } from './components/Authors/AuthorsPage';
import { CardArtistPage } from './components/Authors/CardArtistPage';
import { RegisterAuthor } from './components/Authors/RegisterAuthor';
import { AuthorDashboard } from './components/Authors/AuthorDashboard';
import { AnalyticsDashboard } from './components/Analytics/AnalyticsDashboard';
import { HistoryPage } from './components/History/HistoryPage';
import { AdminPage } from './components/Admin/AdminPage';
import { FeedbackPage } from './components/Feedback/FeedbackPage';
import { CookieBanner, LegalPage } from './components/Legal/LegalPage';
import { useEffect, useState } from 'react';
import { getAccessToken, hydrateAuth } from './lib/auth';
import { ErrorBoundary } from './components/ui/ErrorBoundary';
import { AchievementToast } from './components/Common/AchievementToast/AchievementToast';
import { RequireRole } from './components/ui/RequireRole';

hydrateAuth();

function App() {
  const [isAuthenticated, setIsAuthenticated] = useState(!!getAccessToken());

  useEffect(() => {
    const handleStorageChange = () => {
      setIsAuthenticated(!!getAccessToken());
    };

    window.addEventListener('storage', handleStorageChange);
    window.addEventListener('authChange', handleStorageChange);

    return () => {
      window.removeEventListener('storage', handleStorageChange);
      window.removeEventListener('authChange', handleStorageChange);
    };
  }, []);

  return (
    <BrowserRouter>
      <ErrorBoundary label="app">
        <AchievementToast />
        <CookieBanner />
        <Routes>
          <Route path="/terms" element={<LegalPage kind="terms" />} />
          <Route path="/privacy" element={<LegalPage kind="privacy" />} />
          <Route path="/cookies" element={<LegalPage kind="cookies" />} />
          <Route path="/login" element={<Login />} />
          <Route path="/register" element={<Register />} />
          <Route
            path="/"
            element={isAuthenticated ? <Home /> : <Navigate to="/login" />}
          />
          <Route
            path="/about"
            element={isAuthenticated ? <About /> : <Navigate to="/login" />}
          />
          <Route
            path="/feedback"
            element={isAuthenticated ? <FeedbackPage /> : <Navigate to="/login" />}
          />
          <Route 
            path="/game/hexagon" 
            element={isAuthenticated ? <HexagonGame /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/game/flappy" 
            element={isAuthenticated ? <FlappyGame /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/game/memory" 
            element={isAuthenticated ? <MemoryGame /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/game/towers" 
            element={isAuthenticated ? <TowerGame /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/game/hanoi" 
            element={isAuthenticated ? <HanoiTower /> : <Navigate to="/login" />} 
          />
          <Route
            path="/game/twenty48"
            element={isAuthenticated ? <Twenty48Game /> : <Navigate to="/login" />}
          />
          <Route
            path="/game/gears"
            element={isAuthenticated ? <GearsGame /> : <Navigate to="/login" />}
          />
          <Route
            path="/game/companion"
            element={isAuthenticated ? <CompanionGame /> : <Navigate to="/login" />}
          />
          <Route 
            path="/leaderboard" 
            element={isAuthenticated ? <LeaderboardFull /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/profile" 
            element={isAuthenticated ? <Profile /> : <Navigate to="/login" />} 
          />        
          <Route 
            path="/shop" 
            element={isAuthenticated ? <Shop /> : <Navigate to="/login" />} 
          />
          <Route
            path="/shop/item/:id"
            element={isAuthenticated ? <ShopItemDetail /> : <Navigate to="/login" />}
          />
          <Route 
            path="/infiniteshop" 
            element={isAuthenticated ? <ShopWithInfiniteScroll /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/inventory" 
            element={isAuthenticated ? <RequireRole roles={['author', 'admin']}><InventoryPage /></RequireRole> : <Navigate to="/login" />} 
          />
          <Route 
            path="/inventory/:id" 
            element={isAuthenticated ? <InventoryItemDetail /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/subscription" 
            element={isAuthenticated ? <Subscription /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/authors" 
            element={isAuthenticated ? <AuthorsPage /> : <Navigate to="/login" />} 
          />
          <Route
            path="/register-author"
            element={isAuthenticated ? <RegisterAuthor /> : <Navigate to="/login" />}
          />
          <Route
            path="/author/dashboard"
            element={isAuthenticated ? <AuthorDashboard /> : <Navigate to="/login" />}
          />
          <Route
            path="/authors/:artistId"
            element={isAuthenticated ? <CardArtistPage /> : <Navigate to="/login" />}
          />
          <Route 
            path="/analytics" 
            element={isAuthenticated ? <AnalyticsDashboard /> : <Navigate to="/login" />} 
          />
          <Route 
            path="/history" 
            element={isAuthenticated ? <HistoryPage /> : <Navigate to="/login" />} 
          />
          <Route
            path="/admin"
            element={isAuthenticated ? <AdminPage /> : <Navigate to="/login" />}
          />
        </Routes>
      </ErrorBoundary>
    </BrowserRouter>
  );
}

export default App;

