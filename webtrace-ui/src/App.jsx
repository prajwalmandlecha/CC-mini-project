import { useState, useEffect, useRef, useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';

const API_URL = import.meta.env.VITE_API_URL || 'http://localhost:8080';

function HighlightSnippet({ text, terms }) {
    if (!text || !terms || terms.length === 0) return <span>{text}</span>;

    // Escape regex characters in terms
    const escapedTerms = terms.map(t => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
    const regex = new RegExp(`(${escapedTerms.join('|')})`, 'gi');

    const parts = text.split(regex);

    return (
        <span>
            {parts.map((part, i) =>
                regex.test(part) ? <mark key={i}>{part}</mark> : <span key={i}>{part}</span>
            )}
        </span>
    );
}

function ResultCard({ title, url, snippet, score, docId, queryTerms, index }) {
    const displayUrl = url ? (url.startsWith('http') ? url.replace(/^https?:\/\//, '') : url) : '';
    return (
        <div className="result-card" style={{ animationDelay: `${index * 0.05}s` }}>
            <div className="result-url">{displayUrl}</div>
            <a href={url || '#'} className="result-title" target="_blank" rel="noopener noreferrer">
                {title}
            </a>
            <div className="result-snippet">
                <HighlightSnippet text={snippet} terms={queryTerms} />
            </div>
            <div className="result-meta">
                <span>score: {typeof score === 'number' ? score.toFixed(3) : score}</span>
                <span>·</span>
                <span>doc_id: {docId}</span>
            </div>
        </div>
    );
}

function SkeletonCard() {
    return (
        <div className="skeleton-card">
            <div className="skeleton-line url"></div>
            <div className="skeleton-line title"></div>
            <div className="skeleton-line text"></div>
            <div className="skeleton-line text"></div>
            <div className="skeleton-line text short"></div>
            <div className="skeleton-line meta"></div>
        </div>
    );
}

function EmptyState({ query }) {
    return (
        <div className="state-message">
            <h3>No results found for "{query}"</h3>
            <p>Try using different or shorter keywords.</p>
        </div>
    );
}

function ErrorState({ message, onRetry }) {
    return (
        <div className="state-message error">
            <h3>Connection Error</h3>
            <p>{message}</p>
            <button className="retry-button" onClick={onRetry}>Retry Search</button>
        </div>
    );
}

function SystemInfo() {
    return (
        <div className="system-info">
            <div>built on HDFS + MapReduce</div>
            <div className="system-info-tags">
                <span className="system-tag">274,351 articles</span>
                <span className="system-tag">TF-IDF</span>
                <span className="system-tag">3 VMs</span>
            </div>
        </div>
    );
}

export default function App() {
    const [searchParams, setSearchParams] = useSearchParams();
    const urlQuery = searchParams.get('q') || '';

    const [inputValue, setInputValue] = useState(urlQuery);
    const [results, setResults] = useState(null);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState(null);
    const [stats, setStats] = useState({ count: 0, time_ms: 0, cached: false });
    const [lastQuery, setLastQuery] = useState('');

    const inputRef = useRef(null);
    const timerRef = useRef(null);

    useEffect(() => {
        if (urlQuery) performSearch(urlQuery);
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    const performSearch = async (query) => {
        if (!query.trim()) {
            setResults(null);
            setError(null);
            return;
        }

        setLoading(true);
        setError(null);
        setLastQuery(query);
        setSearchParams({ q: query });

        try {
            const res = await fetch(`${API_URL}/search?q=${encodeURIComponent(query)}`);
            if (!res.ok) throw new Error('Failed to fetch results from server');

            const data = await res.json();
            setResults(data.results || []);
            setStats({
                count: (data.results || []).length,
                time_ms: data.time_ms || 0,
                cached: data.cached || false
            });
        } catch (err) {
            console.error(err);
            setError(err.message || 'An unknown error occurred');
            setResults(null);
        } finally {
            setLoading(false);
        }
    };

    const handleInputChange = (e) => {
        const val = e.target.value;
        setInputValue(val);

        // Clear results immediately if empty
        if (!val.trim()) {
            setSearchParams({});
            setResults(null);
            setError(null);
            clearTimeout(timerRef.current);
            return;
        }

        // Debounce search
        if (timerRef.current) clearTimeout(timerRef.current);
        timerRef.current = setTimeout(() => {
            performSearch(val);
        }, 300);
    };

    const handleKeyDown = (e) => {
        if (e.key === 'Enter') {
            e.preventDefault();
            if (timerRef.current) clearTimeout(timerRef.current);
            performSearch(inputValue);
        } else if (e.key === 'Escape') {
            setInputValue('');
            setSearchParams({});
            setResults(null);
            setError(null);
            if (timerRef.current) clearTimeout(timerRef.current);
        }
    };

    const isHomeState = !searchParams.has('q') && !results && !loading && !error;

    const queryTerms = useMemo(() => {
        return lastQuery.split(/\s+/).filter(Boolean);
    }, [lastQuery]);

    const getTimeColorClass = (time) => {
        if (time < 50) return 'good';
        if (time <= 200) return 'warn';
        return 'bad';
    };

    return (
        <div className={`app-container ${isHomeState ? 'home-state' : ''}`}>
            <div className="search-header">
                <div className={isHomeState ? '' : 'search-header-top'}>
                    <a href="/" className="logo">WebTrace_</a>

                    <div className="search-input-wrapper">
                        <input
                            ref={inputRef}
                            type="text"
                            className="search-input"
                            placeholder="search 274,351 wikipedia articles..."
                            value={inputValue}
                            onChange={handleInputChange}
                            onKeyDown={handleKeyDown}
                            autoFocus
                        />
                        {isHomeState && (
                            <div className="search-hint">↵ to search · Esc to clear</div>
                        )}
                    </div>
                </div>

                {!isHomeState && !loading && !error && results !== null && (
                    <div className="status-bar">
                        <span>{stats.count} results</span>
                        <span>·</span>
                        <span className={`status-time ${getTimeColorClass(stats.time_ms)}`}>
                            {stats.time_ms.toFixed(0)}ms
                        </span>
                        {stats.cached && (
                            <>
                                <span>·</span>
                                <span className="status-badge cached">cache hit</span>
                            </>
                        )}
                    </div>
                )}
            </div>

            <div className="results-container">
                {loading && (
                    <>
                        <SkeletonCard />
                        <SkeletonCard />
                        <SkeletonCard />
                    </>
                )}

                {error && !loading && (
                    <ErrorState message={error} onRetry={() => performSearch(inputValue)} />
                )}

                {!loading && !error && results !== null && results.length === 0 && (
                    <EmptyState query={lastQuery} />
                )}

                {!loading && !error && results !== null && results.length > 0 && (
                    results.map((result, i) => (
                        <ResultCard
                            key={result.doc_id || i}
                            index={i}
                            title={result.title}
                            url={result.url}
                            snippet={result.snippet}
                            score={result.score}
                            docId={result.doc_id}
                            queryTerms={queryTerms}
                        />
                    ))
                )}
            </div>

            <SystemInfo />
        </div>
    );
}